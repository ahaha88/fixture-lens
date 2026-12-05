package analyzer_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/fixture-lens/fixture-lens/internal/analyzer"
	"github.com/fixture-lens/fixture-lens/internal/config"
)

func TestAnalyzeScopesCrossPackageHelpersAndCycles(t *testing.T) {
	ws := t.TempDir()
	write := func(rel, content string) string {
		p := filepath.Join(ws, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	write("go.mod", "module example.com/an\n\ngo 1.24\n")
	write("internal/cyclea/a.go", `package cyclea

import (
	"database/sql"
	"testing"
	"example.com/an/internal/cycleb"
	tf "github.com/go-testfixtures/testfixtures/v3"
)

func SetupA(t *testing.T, db *sql.DB) {
	_, _ = tf.New(tf.Database(db), tf.Files("testdata/users.yaml"))
	cycleb.SetupB(t, db)
}
`)
	write("internal/cycleb/b.go", `package cycleb

import (
	"database/sql"
	"testing"
	"example.com/an/internal/cyclea"
)

func SetupB(t *testing.T, db *sql.DB) {
	cyclea.SetupA(t, db)
}
`)

	testGo := `package app

import (
	"database/sql"
	"path/filepath"
	"testing"
	"example.com/an/internal/cyclea"
	tf "github.com/go-testfixtures/testfixtures/v3"
)

const baseDir = "testdata"
const targetID = 103

func TestSample(t *testing.T) {
	var db *sql.DB
	_, _ = tf.New(
		tf.Database(db),
		tf.Files(filepath.Join(baseDir, "orders.yaml")),
	)
	cyclea.SetupA(t, db)
	x := targetID
	_ = x
}
`
	testPath := write("sample_test.go", testGo)

	cfg := config.Default()
	an := analyzer.New(ws, "example.com/an", cfg)
	res := an.AnalyzeFile(testPath, testGo)
	if len(res.Loads) < 2 {
		t.Fatalf("expected at least 2 fixture load calls (direct + helper), got %d: %+v", len(res.Loads), res.Loads)
	}

	// Verify targetID resolves to "103" at cursor position
	tgt := res.TargetAt(20, 8) // line 20 (0-based): `\tx := targetID`
	if tgt == nil || tgt.Kind != analyzer.TargetValue || tgt.Value != "103" {
		t.Fatalf("expected TargetValue=103 at targetID, got %+v", tgt)
	}
}

func TestAnalyzeBrokenGoSyntaxDoesNotPanic(t *testing.T) {
	ws := t.TempDir()
	cfg := config.Default()
	an := analyzer.New(ws, "", cfg)
	res := an.AnalyzeFile(filepath.Join(ws, "broken_test.go"), "package app\nfunc TestBroken(t *testing.T) {\n\tx := (\n")
	if res == nil {
		t.Fatalf("expected non-nil empty result on broken Go syntax")
	}
}
