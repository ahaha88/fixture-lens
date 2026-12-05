package yamlidx_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fixture-lens/fixture-lens/internal/yamlidx"
)

func TestIndexerSingleAndMultiTableWithExactLines(t *testing.T) {
	ws := t.TempDir()
	singlePath := filepath.Join(ws, "users.yaml")
	singleYAML := `- id: 101
  name: Tanaka
  extra: null

- id: 102
  name: "Line1\nLine2"
  extra: "ok"
`
	if err := os.WriteFile(singlePath, []byte(singleYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	multiPath := filepath.Join(ws, "bundle.yaml")
	multiYAML := `# comment
orders:
  - id: 1
    total: 100

users:
  - id: 101
    name: Tanaka
`
	if err := os.WriteFile(multiPath, []byte(multiYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	emptyPath := filepath.Join(ws, "empty.yaml")
	if err := os.WriteFile(emptyPath, []byte("[]\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	brokenPath := filepath.Join(ws, "broken.yaml")
	if err := os.WriteFile(brokenPath, []byte("- id: 1\n  bad: [unclosed\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tplPath := filepath.Join(ws, "templated.yaml")
	if err := os.WriteFile(tplPath, []byte("- id: 1\n  created_at: {{ .Now }}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	idx := yamlidx.NewIndexer()

	// Single table
	tables, err := idx.LoadFile(singlePath, ws, false)
	if err != nil {
		t.Fatalf("LoadFile single failed: %v", err)
	}
	if len(tables) != 1 || tables[0].Name != "users" || len(tables[0].Rows) != 2 {
		t.Fatalf("unexpected single table: %+v", tables)
	}
	if tables[0].Rows[0].Line != 1 || tables[0].Rows[1].Line != 5 {
		t.Errorf("row 1-based lines = [%d, %d], want [1, 5]", tables[0].Rows[0].Line, tables[0].Rows[1].Line)
	}
	if !tables[0].Rows[0].Values["extra"].IsNull {
		t.Errorf("expected row 0 extra to be null")
	}
	if tables[0].Rows[1].Values["name"].Raw != "Line1\nLine2" {
		t.Errorf("expected newline preserved in raw value, got %q", tables[0].Rows[1].Values["name"].Raw)
	}

	// Multi table
	mtables, err := idx.LoadFile(multiPath, ws, true)
	if err != nil {
		t.Fatalf("LoadFile multi failed: %v", err)
	}
	if len(mtables) != 2 {
		t.Fatalf("expected 2 tables, got %d", len(mtables))
	}
	if mtables[0].Name != "orders" || mtables[0].KeyLine != 2 {
		t.Errorf("orders table = (%q, KeyLine=%d), want (orders, 2)", mtables[0].Name, mtables[0].KeyLine)
	}
	if mtables[1].Name != "users" || mtables[1].KeyLine != 6 {
		t.Errorf("users table = (%q, KeyLine=%d), want (users, 6)", mtables[1].Name, mtables[1].KeyLine)
	}

	// Empty table
	etables, err := idx.LoadFile(emptyPath, ws, false)
	if err != nil || len(etables) != 1 || len(etables[0].Rows) != 0 {
		t.Errorf("empty table = (%+v, err=%v), want 1 table with 0 rows", etables, err)
	}

	// Broken YAML returns error
	if _, err := idx.LoadFile(brokenPath, ws, false); err == nil {
		t.Errorf("expected error for broken.yaml")
	}

	// Template YAML returns error (safely skipped)
	if _, err := idx.LoadFile(tplPath, ws, false); err == nil {
		t.Errorf("expected error for templated.yaml")
	}

	// Cache invalidation on file update
	time.Sleep(15 * time.Millisecond)
	if err := os.WriteFile(singlePath, []byte("- id: 999\n  name: Updated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	updated, err := idx.LoadFile(singlePath, ws, false)
	if err != nil || len(updated[0].Rows) != 1 || updated[0].Rows[0].Values["id"].Raw != "999" {
		t.Errorf("cache did not refresh after mtime/size update: %+v err=%v", updated, err)
	}
}
