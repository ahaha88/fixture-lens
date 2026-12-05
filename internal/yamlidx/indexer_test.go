package yamlidx_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

func TestIndexerRejectsOversizedYAMLFile(t *testing.T) {
	ws := t.TempDir()
	bigPath := filepath.Join(ws, "huge.yaml")
	f, err := os.Create(bigPath)
	if err != nil {
		t.Fatal(err)
	}
	// Create a sparse file > MaxYAMLFileBytes without writing 10 MiB to disk.
	if err := f.Truncate(yamlidx.MaxYAMLFileBytes + 64); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()

	idx := yamlidx.NewIndexer()
	if _, err := idx.LoadFile(bigPath, ws, false); err == nil {
		t.Fatalf("expected error for YAML file exceeding MaxYAMLFileBytes")
	}
}

func TestIndexerBoundsDeeplyNestedYAMLAndAliasExpansion(t *testing.T) {
	ws := t.TempDir()

	// 1. Deeply nested mapping (50 levels)
	var deep strings.Builder
	deep.WriteString("- id: 1\n  meta:\n")
	for i := 0; i < 50; i++ {
		deep.WriteString(strings.Repeat("  ", i+2))
		fmt.Fprintf(&deep, "k%d:\n", i)
	}
	deep.WriteString(strings.Repeat("  ", 52) + "leaf: ok\n")
	deepPath := filepath.Join(ws, "deep.yaml")
	if err := os.WriteFile(deepPath, []byte(deep.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. Alias expansion ("billion laughs" style nested anchors)
	aliasYAML := `- id: 2
  a0: &a0 ["x", "x", "x", "x"]
  a1: &a1 [*a0, *a0, *a0, *a0]
  a2: &a2 [*a1, *a1, *a1, *a1]
  a3: &a3 [*a2, *a2, *a2, *a2]
  a4: &a4 [*a3, *a3, *a3, *a3]
  a5: &a5 [*a4, *a4, *a4, *a4]
  a6: &a6 [*a5, *a5, *a5, *a5]
  bomb: [*a6, *a6, *a6, *a6]
`
	aliasPath := filepath.Join(ws, "alias.yaml")
	if err := os.WriteFile(aliasPath, []byte(aliasYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	idx := yamlidx.NewIndexer()

	deepTables, err := idx.LoadFile(deepPath, ws, false)
	if err != nil {
		t.Fatalf("deep nested LoadFile failed: %v", err)
	}
	metaVal := deepTables[0].Rows[0].Values["meta"].Raw
	if !strings.Contains(metaVal, "{…}") || len(metaVal) > 300 {
		t.Errorf("expected bounded deep nested representation with '{…}', got len=%d val=%q", len(metaVal), metaVal)
	}

	t0 := time.Now()
	aliasTables, err := idx.LoadFile(aliasPath, ws, false)
	if err != nil {
		t.Fatalf("alias YAML LoadFile failed: %v", err)
	}
	if time.Since(t0) > time.Second {
		t.Errorf("alias YAML took too long: %v", time.Since(t0))
	}
	bombVal := aliasTables[0].Rows[0].Values["bomb"].Raw
	if len(bombVal) > 300 || !strings.Contains(bombVal, "…") {
		t.Errorf("expected bounded alias serialization, got len=%d val=%q", len(bombVal), bombVal)
	}
}

func TestIndexerCacheIsBounded(t *testing.T) {
	ws := t.TempDir()
	idx := yamlidx.NewIndexer()
	total := yamlidx.MaxCacheEntries + 20
	for i := 0; i < total; i++ {
		p := filepath.Join(ws, fmt.Sprintf("f_%04d.yaml", i))
		if err := os.WriteFile(p, []byte(fmt.Sprintf("- id: %d\n", i)), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := idx.LoadFile(p, ws, false); err != nil {
			t.Fatalf("LoadFile %d failed: %v", i, err)
		}
	}
	if got := idx.CacheLen(); got > yamlidx.MaxCacheEntries {
		t.Errorf("cache size = %d, want <= %d", got, yamlidx.MaxCacheEntries)
	}
}
