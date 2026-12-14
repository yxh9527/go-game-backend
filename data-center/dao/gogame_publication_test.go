package dao

import (
	"context"
	"database/sql/driver"
	"errors"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"strings"
	"testing"
)

const publicationFixture = `{"requestId":"publication-sql-test","configHash":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","agents":[11,22],"row":{"state":1,"agent_id":1,"start_time":2000000000000,"init_point":100}}`

func TestGogamePublicationReplaysFrozenResults(t *testing.T) {
	db, script := gogameTestDB(t,
		gogameSQLStep{contains: "INSERT INTO gg_match_publication"},
		gogameSQLStep{contains: "SELECT config_hash,match_ids", columns: []string{"config_hash", "match_ids"}, values: [][]driver.Value{{strings.Repeat("a", 64), "[8,9]"}}},
		gogameSQLStep{contains: "SELECT * FROM gg_match WHERE id=?", columns: []string{"id", "agent_id", "state"}, values: [][]driver.Value{{int64(8), int64(11), int64(1)}}},
		gogameSQLStep{contains: "SELECT * FROM gg_match WHERE id=?", columns: []string{"id", "agent_id", "state"}, values: [][]driver.Value{{int64(9), int64(22), int64(1)}}},
	)
	result, err := (&DBDao{manager: db}).GogameCall(context.Background(), "publishMatches", publicationFixture)
	if err != nil || len(result.([]map[string]any)) != 2 || len(script.steps) != 0 {
		t.Fatalf("replay failed %v %v", result, err)
	}
	if script.log[len(script.log)-1] != "commit" {
		t.Fatal(script.log)
	}
}

func TestGogamePublicationCreatesIndependentRowsAtomically(t *testing.T) {
	steps := []gogameSQLStep{
		{contains: "INSERT INTO gg_match_publication"},
		{contains: "SELECT config_hash,match_ids", columns: []string{"config_hash", "match_ids"}, values: [][]driver.Value{{strings.Repeat("a", 64), "[]"}}},
	}
	for i, agent := range []int64{11, 22} {
		agent := agent
		steps = append(steps, gogameSQLStep{contains: "INSERT INTO gg_match (", insertID: int64(i + 8), check: func(args []driver.NamedValue) {
			if args[0].Value != agent {
				t.Fatalf("wrong agent %v", args)
			}
		}}, gogameSQLStep{contains: "SELECT * FROM gg_match WHERE id=?", columns: []string{"id", "agent_id"}, values: [][]driver.Value{{int64(i + 8), agent}}})
	}
	steps = append(steps, gogameSQLStep{contains: "UPDATE gg_match_publication", check: func(args []driver.NamedValue) {
		if args[0].Value != "[8,9]" {
			t.Fatal(args)
		}
	}})
	db, script := gogameTestDB(t, steps...)
	_, err := (&DBDao{manager: db}).GogameCall(context.Background(), "publishMatches", publicationFixture)
	if err != nil || len(script.steps) != 0 || script.log[len(script.log)-1] != "commit" {
		t.Fatalf("publication failed %v %v", err, script.log)
	}
}

func TestGogamePublicationRollsBackAndRejectsChangedConfiguration(t *testing.T) {
	for _, changed := range []bool{false, true} {
		hash := strings.Repeat("a", 64)
		if changed {
			hash = strings.Repeat("b", 64)
		}
		steps := []gogameSQLStep{{contains: "INSERT INTO gg_match_publication"}, {contains: "SELECT config_hash,match_ids", columns: []string{"config_hash", "match_ids"}, values: [][]driver.Value{{hash, "[]"}}}}
		if !changed {
			steps = append(steps, gogameSQLStep{contains: "INSERT INTO gg_match (", insertID: 8}, gogameSQLStep{contains: "SELECT * FROM gg_match WHERE id=?", columns: []string{"id"}, values: [][]driver.Value{{int64(8)}}}, gogameSQLStep{contains: "INSERT INTO gg_match (", err: errors.New("second insert failed")})
		}
		db, script := gogameTestDB(t, steps...)
		_, err := (&DBDao{manager: db}).GogameCall(context.Background(), "publishMatches", publicationFixture)
		if err == nil || len(script.steps) != 0 || script.log[len(script.log)-1] != "rollback" {
			t.Fatalf("expected rollback %v %v", err, script.log)
		}
		if changed && status.Code(err) != codes.FailedPrecondition {
			t.Fatal(err)
		}
	}
}
