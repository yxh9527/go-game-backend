package dao

import (
	"context"
	"encoding/json"
	"regexp"
	"sort"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"

	"app/tables/gogame"
)

var publicationRequestID = regexp.MustCompile(`^[A-Za-z0-9_-]{16,80}$`)
var publicationHash = regexp.MustCompile(`^[a-f0-9]{64}$`)

func (dd *DBDao) gogamePublishMatches(ctx context.Context, raw string) (any, error) {
	var args struct {
		RequestId  string                     `json:"requestId"`
		ConfigHash string                     `json:"configHash"`
		Agents     []int64                    `json:"agents"`
		Row        map[string]json.RawMessage `json:"row"`
	}
	if err := DecodeGogameJSON(raw, &args); err != nil {
		return nil, err
	}
	if !publicationRequestID.MatchString(args.RequestId) || !publicationHash.MatchString(args.ConfigHash) {
		return nil, status.Error(codes.InvalidArgument, "invalid publication identity")
	}
	values, err := gogameValues(&gogame.Match{}, args.Row)
	if err != nil {
		return nil, err
	}
	if gogameNumber(values["state"]) != 1 {
		return nil, status.Error(codes.InvalidArgument, "publication requires registering matches")
	}
	agents := append([]int64(nil), args.Agents...)
	sort.Slice(agents, func(i, j int) bool { return agents[i] < agents[j] })
	for i, id := range agents {
		if id <= 0 || id > 9007199254740991 || (i > 0 && agents[i-1] == id) {
			return nil, status.Error(codes.InvalidArgument, "invalid publication agent")
		}
	}
	var saved []map[string]any
	err = dd.manager.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// The insert and row lock serialize concurrent retries, including other Match instances.
		_, e := tx.Statement.ConnPool.ExecContext(ctx, "INSERT INTO gg_match_publication (request_id,config_hash,match_ids,created_at) VALUES (?,?,?,?) ON DUPLICATE KEY UPDATE request_id=request_id", args.RequestId, args.ConfigHash, "[]", time.Now().Unix())
		if e != nil {
			return e
		}
		docs, e := gogameRows(ctx, tx, "SELECT config_hash,match_ids FROM gg_match_publication WHERE request_id=? FOR UPDATE", args.RequestId)
		if e != nil {
			return e
		}
		if len(docs) != 1 || docs[0]["config_hash"] != args.ConfigHash {
			return status.Error(codes.FailedPrecondition, "publication configuration changed; use a new request ID")
		}
		var ids []int64
		if e = json.Unmarshal([]byte(docs[0]["match_ids"].(string)), &ids); e != nil {
			return e
		}
		if len(ids) > 0 {
			for _, id := range ids {
				row, err := gogameOne(ctx, tx, "gg_match", id)
				if err != nil {
					return err
				}
				if row == nil {
					return status.Error(codes.FailedPrecondition, "published match is missing")
				}
				saved = append(saved, row)
			}
			return nil
		}
		if len(agents) == 0 {
			return status.Error(codes.FailedPrecondition, "no agents available")
		}
		if gogameNumber(values["start_time"]) <= time.Now().UnixMilli() {
			return status.Error(codes.InvalidArgument, "publication start time must be in the future")
		}
		for _, agent := range agents {
			row := make(map[string]any, len(values))
			for key, value := range values {
				row[key] = value
			}
			row["agent_id"] = agent
			created, err := gogameInsert(ctx, tx, "gg_match", row)
			if err != nil {
				return err
			}
			saved = append(saved, created)
			ids = append(ids, gogameNumber(created["id"]))
		}
		encoded, e := json.Marshal(ids)
		if e != nil {
			return e
		}
		_, e = tx.Statement.ConnPool.ExecContext(ctx, "UPDATE gg_match_publication SET match_ids=? WHERE request_id=?", string(encoded), args.RequestId)
		return e
	})
	return saved, err
}
