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

func TestAnalyzeTwoSiblingEmptyTestMainsDoNotRecurse(t *testing.T) {
	ws := t.TempDir()
	fileA := filepath.Join(ws, "a_test.go")
	fileB := filepath.Join(ws, "b_test.go")

	srcA := `package app

import "testing"

func TestMain(m *testing.M) {}

func TestOne(t *testing.T) {}
`
	srcB := `package app

import "testing"

func TestMain(m *testing.M) {}

func TestTwo(t *testing.T) {}
`
	if err := os.WriteFile(fileA, []byte(srcA), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte(srcB), 0o644); err != nil {
		t.Fatal(err)
	}

	an := analyzer.New(ws, "example.com/dup", config.Default())
	res := an.AnalyzeFile(fileA, srcA)
	if res == nil {
		t.Fatalf("expected non-nil analysis result")
	}
	if len(res.MainLoads) != 0 {
		t.Errorf("expected 0 MainLoads, got %d", len(res.MainLoads))
	}
}

func TestAnalyzeSkipsSymlinkedGoFilesEscapingModuleRoot(t *testing.T) {
	parentRaw := t.TempDir()
	parent, err := filepath.EvalSymlinks(parentRaw)
	if err != nil {
		parent = parentRaw
	}

	outsideDir := filepath.Join(parent, "outside")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outsideEnvGo := filepath.Join(outsideDir, "secret_env.go")
	if err := os.WriteFile(outsideEnvGo, []byte("package app\n\nconst outsideSecret = \"LEAKED\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outsideMainGo := filepath.Join(outsideDir, "outside_main_test.go")
	if err := os.WriteFile(outsideMainGo, []byte(`package app

import (
	"database/sql"
	"testing"
	"github.com/go-testfixtures/testfixtures/v3"
)

func TestMain(m *testing.M) {
	var db *sql.DB
	_, _ = testfixtures.New(testfixtures.Database(db), testfixtures.Files("testdata/users.yaml"))
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	outsideHelperGo := filepath.Join(outsideDir, "helper.go")
	if err := os.WriteFile(outsideHelperGo, []byte(`package exthelper

import (
	"database/sql"
	"testing"
	"github.com/go-testfixtures/testfixtures/v3"
)

func LoadOutside(t *testing.T, db *sql.DB) {
	_, _ = testfixtures.New(testfixtures.Database(db), testfixtures.Files("testdata/users.yaml"))
}
`), 0o644); err != nil {
		t.Fatal(err)
	}

	modRoot := filepath.Join(parent, "mod")
	helperPkgDir := filepath.Join(modRoot, "internal", "exthelper")
	if err := os.MkdirAll(helperPkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modRoot, "go.mod"), []byte("module example.com/sym\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideEnvGo, filepath.Join(modRoot, "linked_env.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideMainGo, filepath.Join(modRoot, "linked_main_test.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideHelperGo, filepath.Join(helperPkgDir, "helper.go")); err != nil {
		t.Fatal(err)
	}

	testSrc := `package app

import (
	"database/sql"
	"testing"
	"example.com/sym/internal/exthelper"
)

func TestSym(t *testing.T) {
	var db *sql.DB
	exthelper.LoadOutside(t, db)
}
`
	testPath := filepath.Join(modRoot, "sym_test.go")
	if err := os.WriteFile(testPath, []byte(testSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	an := analyzer.New(modRoot, "example.com/sym", config.Default())
	res := an.AnalyzeFile(testPath, testSrc)
	if _, leaked := res.PackageEnv["outsideSecret"]; leaked {
		t.Errorf("symlinked .go file outside moduleRoot leaked PackageEnv constant")
	}
	if len(res.MainLoads) != 0 {
		t.Errorf("symlinked sibling TestMain outside moduleRoot must be skipped, got %+v", res.MainLoads)
	}
	if len(res.Loads) != 0 {
		t.Errorf("symlinked helper .go outside moduleRoot must be skipped, got %+v", res.Loads)
	}
}

func TestAnalyzeSkipsOversizedSiblingGoFile(t *testing.T) {
	ws := t.TempDir()
	bigGo := filepath.Join(ws, "huge_sibling.go")
	f, err := os.Create(bigGo)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(analyzer.MaxGoFileBytes + 64); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()

	testSrc := "package app\n\nimport \"testing\"\n\nfunc TestSmall(t *testing.T) {}\n"
	testPath := filepath.Join(ws, "small_test.go")
	if err := os.WriteFile(testPath, []byte(testSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	an := analyzer.New(ws, "example.com/big", config.Default())
	res := an.AnalyzeFile(testPath, testSrc)
	if res == nil || len(res.Scopes) != 1 {
		t.Fatalf("expected normal analysis despite oversized sibling .go file, got %+v", res)
	}
}
