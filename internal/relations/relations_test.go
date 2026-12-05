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

func TestResolveMultiHopDepth2And3AndCyclicFKs(t *testing.T) {
	orgs := &yamlidx.Table{
		Name:     "orgs",
		FilePath: "/ws/testdata/orgs.yaml",
		RelPath:  "testdata/orgs.yaml",
		Columns:  []string{"id", "name"},
		Rows: []yamlidx.Row{
			{Line: 1, Columns: []string{"id", "name"}, Values: map[string]yamlidx.ColumnValue{
				"id": {Raw: "1"}, "name": {Raw: "Acme"},
			}},
		},
	}
	users := &yamlidx.Table{
		Name:     "users",
		FilePath: "/ws/testdata/users.yaml",
		RelPath:  "testdata/users.yaml",
		Columns:  []string{"id", "org_id", "name"},
		Rows: []yamlidx.Row{
			{Line: 1, Columns: []string{"id", "org_id", "name"}, Values: map[string]yamlidx.ColumnValue{
				"id": {Raw: "10"}, "org_id": {Raw: "1"}, "name": {Raw: "Alice"},
			}},
		},
	}
	orders := &yamlidx.Table{
		Name:     "orders",
		FilePath: "/ws/testdata/orders.yaml",
		RelPath:  "testdata/orders.yaml",
		Columns:  []string{"id", "user_id"},
		Rows: []yamlidx.Row{
			{Line: 1, Columns: []string{"id", "user_id"}, Values: map[string]yamlidx.ColumnValue{
				"id": {Raw: "100"}, "user_id": {Raw: "10"},
			}},
		},
	}
	items := &yamlidx.Table{
		Name:     "order_items",
		FilePath: "/ws/testdata/order_items.yaml",
		RelPath:  "testdata/order_items.yaml",
		Columns:  []string{"id", "order_id", "sku"},
		Rows: []yamlidx.Row{
			{Line: 1, Columns: []string{"id", "order_id", "sku"}, Values: map[string]yamlidx.ColumnValue{
				"id": {Raw: "1000"}, "order_id": {Raw: "100"}, "sku": {Raw: "SKU-1"},
			}},
		},
	}

	tables := []*yamlidx.Table{orgs, users, orders, items}
	hasTable := func(groups []relations.RelatedGroup, name string) bool {
		for _, g := range groups {
			if g.TargetTable.Name == name && len(g.Rows) > 0 {
				return true
			}
		}
		return false
	}

	// Depth 1 from orgs -> reaches users only
	d1 := relations.Resolve(orgs, orgs.Rows[0], tables, nil, 1)
	if !hasTable(d1, "users") || hasTable(d1, "orders") || hasTable(d1, "order_items") {
		t.Errorf("depth 1 from orgs should only reach users, got %+v", d1)
	}

	// Depth 2 from orgs -> reaches users + orders, not order_items
	d2 := relations.Resolve(orgs, orgs.Rows[0], tables, nil, 2)
	if !hasTable(d2, "users") || !hasTable(d2, "orders") || hasTable(d2, "order_items") {
		t.Errorf("depth 2 from orgs should reach users+orders only, got %+v", d2)
	}

	// Depth 3 from orgs -> reaches users + orders + order_items
	d3 := relations.Resolve(orgs, orgs.Rows[0], tables, nil, 3)
	if !hasTable(d3, "users") || !hasTable(d3, "orders") || !hasTable(d3, "order_items") {
		t.Errorf("depth 3 from orgs should reach users+orders+order_items, got %+v", d3)
	}

	// Cyclic FK graph (nodes_a <-> nodes_b) must terminate cleanly without duplicates
	nodesA := &yamlidx.Table{
		Name:     "nodes_a",
		FilePath: "/ws/testdata/nodes_a.yaml",
		Columns:  []string{"id", "b_ref"},
		Rows: []yamlidx.Row{
			{Line: 1, Columns: []string{"id", "b_ref"}, Values: map[string]yamlidx.ColumnValue{
				"id": {Raw: "A1"}, "b_ref": {Raw: "B1"},
			}},
		},
	}
	nodesB := &yamlidx.Table{
		Name:     "nodes_b",
		FilePath: "/ws/testdata/nodes_b.yaml",
		Columns:  []string{"id", "a_ref"},
		Rows: []yamlidx.Row{
			{Line: 1, Columns: []string{"id", "a_ref"}, Values: map[string]yamlidx.ColumnValue{
				"id": {Raw: "B1"}, "a_ref": {Raw: "A1"},
			}},
		},
	}
	cyclicExplicit := []config.RelationConfig{
		{From: "nodes_a.b_ref", To: "nodes_b.id", FromTable: "nodes_a", FromColumn: "b_ref", ToTable: "nodes_b", ToColumn: "id"},
		{From: "nodes_b.a_ref", To: "nodes_a.id", FromTable: "nodes_b", FromColumn: "a_ref", ToTable: "nodes_a", ToColumn: "id"},
	}
	cyc := relations.Resolve(nodesA, nodesA.Rows[0], []*yamlidx.Table{nodesA, nodesB}, cyclicExplicit, 3)
	if len(cyc) != 1 || cyc[0].TargetTable.Name != "nodes_b" || len(cyc[0].Rows) != 1 {
		t.Errorf("expected cyclic FK resolution to return single nodes_b row without loop/duplication, got %+v", cyc)
	}
}
