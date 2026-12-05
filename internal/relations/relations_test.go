package relations_test

import (
	"testing"

	"github.com/fixture-lens/fixture-lens/internal/config"
	"github.com/fixture-lens/fixture-lens/internal/relations"
	"github.com/fixture-lens/fixture-lens/internal/yamlidx"
)

func TestResolveExplicitBeforeConventionAndBidirectional(t *testing.T) {
	users := &yamlidx.Table{
		Name:     "users",
		FilePath: "/ws/testdata/users.yaml",
		RelPath:  "testdata/users.yaml",
		Columns:  []string{"id", "name"},
		Rows: []yamlidx.Row{
			{Line: 1, Columns: []string{"id", "name"}, Values: map[string]yamlidx.ColumnValue{
				"id":   {Raw: "103"},
				"name": {Raw: "Alice"},
			}},
		},
	}
	scores := &yamlidx.Table{
		Name:     "scores",
		FilePath: "/ws/testdata/scores.yaml",
		RelPath:  "testdata/scores.yaml",
		Columns:  []string{"id", "user_id", "author_uid"},
		Rows: []yamlidx.Row{
			{Line: 1, Columns: []string{"id", "user_id", "author_uid"}, Values: map[string]yamlidx.ColumnValue{
				"id":         {Raw: "501"},
				"user_id":    {Raw: "103"},
				"author_uid": {Raw: "101"},
			}},
			{Line: 8, Columns: []string{"id", "user_id", "author_uid"}, Values: map[string]yamlidx.ColumnValue{
				"id":         {Raw: "503"},
				"user_id":    {Raw: "102"},
				"author_uid": {Raw: "103"},
			}},
		},
	}

	explicit := []config.RelationConfig{
		{From: "scores.author_uid", To: "users.id", FromTable: "scores", FromColumn: "author_uid", ToTable: "users", ToColumn: "id"},
	}

	groups := relations.Resolve(users, users.Rows[0], []*yamlidx.Table{users, scores}, explicit, 1)
	if len(groups) != 2 {
		t.Fatalf("expected 2 related groups (explicit + convention), got %d: %+v", len(groups), groups)
	}
	if !groups[0].Explicit || groups[0].FromColumn != "author_uid" || len(groups[0].Rows) != 1 || groups[0].Rows[0].Values["id"].Raw != "503" {
		t.Errorf("first group must be explicit author_uid -> row 503, got %+v", groups[0])
	}
	if groups[1].Explicit || groups[1].FromColumn != "user_id" || len(groups[1].Rows) != 1 || groups[1].Rows[0].Values["id"].Raw != "501" {
		t.Errorf("second group must be convention user_id -> row 501, got %+v", groups[1])
	}

	// Forward lookup (child -> parent): score 501 -> user 103
	fwd := relations.Resolve(scores, scores.Rows[0], []*yamlidx.Table{users, scores}, explicit, 1)
	if len(fwd) != 1 || fwd[0].TargetTable.Name != "users" || fwd[0].Rows[0].Values["id"].Raw != "103" {
		t.Errorf("expected forward lookup score 501 -> user 103, got %+v", fwd)
	}
}
