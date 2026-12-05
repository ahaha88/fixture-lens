package config_test

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/fixture-lens/fixture-lens/internal/config"
)

func TestDefaultConfig(t *testing.T) {
	cfg := config.Default()
	wantHidden := []string{"created_at", "updated_at", "deleted_at"}
	if !reflect.DeepEqual(cfg.HiddenColumns, wantHidden) {
		t.Fatalf("HiddenColumns = %v, want %v", cfg.HiddenColumns, wantHidden)
	}
	if cfg.MaxRows != 10 {
		t.Fatalf("MaxRows = %d, want 10", cfg.MaxRows)
	}
	if cfg.MaxRelationDepth != 1 {
		t.Fatalf("MaxRelationDepth = %d, want 1", cfg.MaxRelationDepth)
	}
	if cfg.MaxHelperDepth != 3 {
		t.Fatalf("MaxHelperDepth = %d, want 3", cfg.MaxHelperDepth)
	}
	if !reflect.DeepEqual(cfg.MatchColumns, []string{"*"}) {
		t.Fatalf("MatchColumns = %v, want [*]", cfg.MatchColumns)
	}
}

func TestLoadFromParentDirAndClampLimits(t *testing.T) {
	rawDir := t.TempDir()
	dir, err := filepath.EvalSymlinks(rawDir)
	if err != nil {
		dir = rawDir
	}
	subDir := filepath.Join(dir, "pkg", "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/testmod\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	yamlCfg := `base_dir: testdata
hidden_columns:
  - created_at
  - secret_token
max_rows: 5
max_relation_depth: 99
max_helper_depth: 99
match_columns:
  - "id"
  - "*_id"
custom_loaders:
  - name: loadCustom
    arg_indices: [1]
    multi_table: true
relations:
  - from: "scores.author_uid"
    to: "users.id"
`
	if err := os.WriteFile(filepath.Join(dir, ".fixture-lens.yaml"), []byte(yamlCfg), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, cfgDir, err := config.Load(subDir, dir)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfgDir != dir {
		t.Errorf("cfgDir = %q, want %q", cfgDir, dir)
	}
	if cfg.MaxRows != 5 {
		t.Errorf("MaxRows = %d, want 5", cfg.MaxRows)
	}
	if cfg.MaxRelationDepth != 3 {
		t.Errorf("MaxRelationDepth = %d, want clamped 3", cfg.MaxRelationDepth)
	}
	if cfg.MaxHelperDepth != 5 {
		t.Errorf("MaxHelperDepth = %d, want clamped 5", cfg.MaxHelperDepth)
	}
	if len(cfg.Relations) != 1 || cfg.Relations[0].FromTable != "scores" || cfg.Relations[0].FromColumn != "author_uid" ||
		cfg.Relations[0].ToTable != "users" || cfg.Relations[0].ToColumn != "id" {
		t.Errorf("unexpected parsed relations: %+v", cfg.Relations)
	}
	if !cfg.MatchesColumn("id") || !cfg.MatchesColumn("user_id") || cfg.MatchesColumn("name") || cfg.MatchesColumn("created_at") {
		t.Errorf("MatchesColumn behaved unexpectedly for id/user_id/name/created_at")
	}

	modRoot, modPath := config.FindModule(subDir)
	if modRoot != dir || modPath != "example.com/testmod" {
		t.Errorf("FindModule = (%q, %q), want (%q, %q)", modRoot, modPath, dir, "example.com/testmod")
	}
}

func TestDefaultMatchesColumnExcludesHidden(t *testing.T) {
	cfg := config.Default()
	if !cfg.MatchesColumn("name") || !cfg.MatchesColumn("id") {
		t.Errorf("default config should match non-hidden columns")
	}
	if cfg.MatchesColumn("created_at") || cfg.MatchesColumn("updated_at") || cfg.MatchesColumn("deleted_at") {
		t.Errorf("default config must exclude hidden columns from matching")
	}
}
