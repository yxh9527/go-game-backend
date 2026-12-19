package dao

import (
	"app/tables/gogame"
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"
)

type fairProofReceipt struct {
	Stored  bool   `json:"stored"`
	Code    uint32 `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

func fairProofRow(record map[string]any, now time.Time) (gogame.FairProof, error) {
	id, _ := record["proofId"].(string)
	row := gogame.FairProof{ID: id, AgentID: gogameNumber(record["agentId"]), RoomID: gogameNumber(record["gameRoomId"]), Inning: gogameNumber(record["currentInning"]), RoomType: gogameNumber(record["roomType"]), Version: gogameNumber(record["version"]), CreatedAt: gogameNumber(record["createdAt"])}
	if len(row.ID) != 64 || row.AgentID <= 0 || row.RoomID <= 0 || row.Inning <= 0 || row.Version < 1 || row.CreatedAt < now.Add(-31*24*time.Hour).UnixMilli() {
		return row, status.Error(codes.InvalidArgument, "invalid proof identity")
	}
	var err error
	row.Commitment, err = fairCommitment(record)
	if err != nil {
		return row, err
	}
	raw, err := json.Marshal(record)
	if err != nil || len(raw) > 500000 {
		return row, status.Error(codes.InvalidArgument, "proof exceeds size limit")
	}
	row.Payload = string(raw)
	return row, nil
}

func (dd *DBDao) gogameFairProofBatch(ctx context.Context, payload string) (any, error) {
	if len(payload) > 2*1024*1024+128 {
		return nil, status.Error(codes.ResourceExhausted, "fair proof batch exceeds size limit")
	}
	var input struct {
		Records []map[string]any `json:"records"`
	}
	if err := DecodeGogameJSON(payload, &input); err != nil {
		return nil, err
	}
	if len(input.Records) == 0 || len(input.Records) > 8 {
		return nil, status.Error(codes.InvalidArgument, "invalid fair proof batch count")
	}
	results := make([]fairProofReceipt, len(input.Records))
	type entry struct {
		row   gogame.FairProof
		index int
	}
	entries := make([]entry, 0, len(input.Records))
	seen := make(map[string]bool, len(input.Records))
	for i, record := range input.Records {
		row, err := fairProofRow(record, time.Now())
		if err != nil {
			results[i] = fairProofReceipt{Code: uint32(status.Code(err)), Message: status.Convert(err).Message()}
			continue
		}
		if seen[row.ID] {
			results[i] = fairProofReceipt{Code: uint32(codes.InvalidArgument), Message: "duplicate proof in batch"}
			continue
		}
		seen[row.ID] = true
		entries = append(entries, entry{row, i})
	}
	if len(entries) == 0 {
		return map[string]any{"results": results}, nil
	}
	// Lock proof IDs consistently across concurrent processes/legacy writers.
	sort.Slice(entries, func(i, j int) bool { return entries[i].row.ID < entries[j].row.ID })
	err := dd.manager.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		marks, ids, args := make([]string, 0, len(entries)), make([]any, 0, len(entries)), make([]any, 0, len(entries)*9)
		for _, e := range entries {
			r := e.row
			marks = append(marks, "(?,?,?,?,?,?,?,?,?)")
			ids = append(ids, r.ID)
			args = append(args, r.ID, r.AgentID, r.RoomID, r.Inning, r.RoomType, r.Version, r.CreatedAt, r.Commitment, r.Payload)
		}
		if _, err := tx.Statement.ConnPool.ExecContext(ctx, "INSERT INTO gg_fair_proof (id,agent_id,room_id,inning,room_type,version,created_at,commitment,payload) VALUES "+strings.Join(marks, ",")+" ON DUPLICATE KEY UPDATE id=id", args...); err != nil {
			return err
		}
		in := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
		saved, err := gogameRows(ctx, tx, "SELECT id,commitment,version,payload FROM gg_fair_proof WHERE id IN ("+in+") ORDER BY id FOR UPDATE", ids...)
		if err != nil {
			return err
		}
		if len(saved) != len(entries) {
			return status.Error(codes.Internal, "fair proof batch row count mismatch")
		}
		rows := make(map[string]map[string]any, len(saved))
		for _, r := range saved {
			id, _ := r["id"].(string)
			rows[id] = r
		}
		var updates []gogame.FairProof
		for _, e := range entries {
			r, old := e.row, rows[e.row.ID]
			if old == nil {
				return status.Error(codes.Internal, "fair proof batch row missing")
			}
			conflict := ""
			version := gogameNumber(old["version"])
			switch {
			case old["commitment"] != r.Commitment:
				conflict = "fair commitment conflict"
			case version == r.Version && old["payload"] != r.Payload:
				conflict = "fair proof version conflict"
			case version < r.Version:
				var prior map[string]any
				if err := DecodeGogameJSON(old["payload"].(string), &prior); err != nil {
					return err
				}
				if err := validateProofUpdate(prior, input.Records[e.index]); err != nil {
					conflict = status.Convert(err).Message()
				} else {
					updates = append(updates, r)
				}
			}
			if conflict != "" {
				results[e.index] = fairProofReceipt{Code: uint32(codes.FailedPrecondition), Message: conflict}
			} else {
				results[e.index] = fairProofReceipt{Stored: true}
			}
		}
		if len(updates) == 0 {
			return nil
		}
		var versions, payloads, where strings.Builder
		args = args[:0]
		for _, r := range updates {
			versions.WriteString(" WHEN ? THEN ?")
			args = append(args, r.ID, r.Version)
		}
		for _, r := range updates {
			payloads.WriteString(" WHEN ? THEN ?")
			args = append(args, r.ID, r.Payload)
			where.WriteString("?,")
		}
		for _, r := range updates {
			args = append(args, r.ID)
		}
		_, err = tx.Statement.ConnPool.ExecContext(ctx, "UPDATE gg_fair_proof SET version=CASE id"+versions.String()+" ELSE version END,payload=CASE id"+payloads.String()+" ELSE payload END WHERE id IN ("+strings.TrimSuffix(where.String(), ",")+")", args...)
		return err
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"results": results}, nil
}
