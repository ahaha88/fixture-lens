package engine_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fixture-lens/fixture-lens/internal/analyzer"
	"github.com/fixture-lens/fixture-lens/internal/engine"
)

func setupEngineWorkspace(t *testing.T, files map[string]string) string {
	t.Helper()
	raw := t.TempDir()
	ws, err := filepath.EvalSymlinks(raw)
	if err != nil {
		ws = raw
	}
	for rel, content := range files {
		p := filepath.Join(ws, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return ws
}

func TestEngineScopeIsolationBetweenTestAAndTestB(t *testing.T) {
	scopeGo := `package app

import (
	"database/sql"
	"testing"
	"github.com/go-testfixtures/testfixtures/v3"
)

func TestA(t *testing.T) {
	var db *sql.DB
	_, _ = testfixtures.New(testfixtures.Database(db), testfixtures.Files("testdata/a/users.yaml"))
	t.Run("sub", func(t *testing.T) {
		subUser := 103
		_ = subUser
	})
}

func TestB(t *testing.T) {
	var db *sql.DB
	_, _ = testfixtures.New(testfixtures.Database(db), testfixtures.Files("testdata/b/users.yaml"))
	bUser := 103
	_ = bUser
}
`
	ws := setupEngineWorkspace(t, map[string]string{
		"go.mod":                "module example.com/engtest\n\ngo 1.24\n",
		"testdata/a/users.yaml": "- id: 103\n  name: AliceFromA\n",
		"testdata/b/users.yaml": "- id: 103\n  name: BobFromB\n",
		"scope_test.go":         scopeGo,
	})
	testFile := filepath.Join(ws, "scope_test.go")
	eng := engine.New(ws)

	lines := strings.Split(scopeGo, "\n")
	var subLine, subCol, bLine, bCol int
	for i, l := range lines {
		if strings.Contains(l, "subUser := 103") {
			subLine = i
			subCol = strings.Index(l, "103")
		}
		if strings.Contains(l, "\tbUser := 103") {
			bLine = i
			bCol = strings.Index(l, "103")
		}
	}

	resA, err := eng.Inspect(testFile, subLine, subCol, nil)
	if err != nil || resA == nil || !strings.Contains(resA.Markdown, "AliceFromA") || strings.Contains(resA.Markdown, "BobFromB") {
		t.Fatalf("expected AliceFromA only in TestA/sub, got: %+v (err=%v)", resA, err)
	}

	resB, err := eng.Inspect(testFile, bLine, bCol, nil)
	if err != nil || resB == nil || !strings.Contains(resB.Markdown, "BobFromB") || strings.Contains(resB.Markdown, "AliceFromA") {
		t.Fatalf("expected BobFromB only in TestB, got: %+v (err=%v)", resB, err)
	}
}

func TestEnginePerformance50Files5000Rows(t *testing.T) {
	files := map[string]string{
		"go.mod": "module example.com/perf\n\ngo 1.24\n",
	}
	for i := 0; i < 50; i++ {
		var b strings.Builder
		for r := 1; r <= 33; r++ {
			fmt.Fprintf(&b, "- id: %d\n  name: item_%d_%d\n  code: CODE_%d_%d\n", i*100+r, i, r, i, r)
		}
		files[fmt.Sprintf("testdata/many/tbl_%02d.yaml", i)] = b.String()
	}
	testGo := `package perf

import (
	"database/sql"
	"testing"
	"github.com/go-testfixtures/testfixtures/v3"
)

func TestPerf(t *testing.T) {
	var db *sql.DB
	_, _ = testfixtures.New(testfixtures.Database(db), testfixtures.Directory("testdata/many"))
	target := 101
	_ = target
}
`
	files["perf_test.go"] = testGo
	ws := setupEngineWorkspace(t, files)
	testFile := filepath.Join(ws, "perf_test.go")

	eng := engine.New(ws)
	eng.SetDocument(testFile, testGo)

	t0 := time.Now()
	res, err := eng.Inspect(testFile, 11, 11, nil)
	firstDur := time.Since(t0)
	if err != nil || res == nil || !strings.Contains(res.Markdown, "item_1_1") {
		t.Fatalf("first inspect failed: res=%+v err=%v", res, err)
	}
	if firstDur > 500*time.Millisecond {
		t.Errorf("NFR-005 initial index+inspect took %v, want <= 500ms", firstDur)
	}

	t1 := time.Now()
	res2, err := eng.Inspect(testFile, 11, 11, nil)
	cachedDur := time.Since(t1)
	if err != nil || res2 == nil {
		t.Fatalf("cached inspect failed: err=%v", err)
	}
	if cachedDur > 100*time.Millisecond {
		t.Errorf("NFR-005 cached inspect took %v, want <= 100ms", cachedDur)
	}
}

func TestEngineBaseDirCannotBypassWorkspaceBoundary(t *testing.T) {
	parentRaw := t.TempDir()
	parent, err := filepath.EvalSymlinks(parentRaw)
	if err != nil {
		parent = parentRaw
	}
	outsideSecret := filepath.Join(parent, "secret.yaml")
	if err := os.WriteFile(outsideSecret, []byte("- id: 999\n  name: LEAKED_SECRET\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		baseDir string
		rawPath string
	}{
		{name: "root_slash", baseDir: "/", rawPath: outsideSecret},
		{name: "dotdot_escape", baseDir: "../../..", rawPath: "../secret.yaml"},
		{name: "parent_relative", baseDir: "..", rawPath: "secret.yaml"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ws := filepath.Join(parent, "ws_"+tc.name)
			if err := os.MkdirAll(filepath.Join(ws, "testdata"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module example.com/bd\n\ngo 1.24\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(ws, ".fixture-lens.yaml"), []byte(fmt.Sprintf("base_dir: %q\n", tc.baseDir)), 0o644); err != nil {
				t.Fatal(err)
			}
			testGo := fmt.Sprintf(`package app

import (
	"database/sql"
	"testing"
	"github.com/go-testfixtures/testfixtures/v3"
)

func TestEscape(t *testing.T) {
	var db *sql.DB
	_, _ = testfixtures.New(testfixtures.Database(db), testfixtures.Files(%q))
}
`, tc.rawPath)
			testFile := filepath.Join(ws, "escape_test.go")
			if err := os.WriteFile(testFile, []byte(testGo), 0o644); err != nil {
				t.Fatal(err)
			}

			eng := engine.New(ws)
			listRes, err := eng.ListFixtures(testFile, nil)
			if err != nil {
				t.Fatalf("ListFixtures failed: %v", err)
			}
			if len(listRes.Fixtures) != 0 {
				t.Fatalf("expected 0 fixtures when base_dir=%q tries to escape boundary, got %+v", tc.baseDir, listRes.Fixtures)
			}

			lines := strings.Split(testGo, "\n")
			var line, col int
			for i, l := range lines {
				if idx := strings.Index(l, tc.rawPath); idx >= 0 {
					line, col = i, idx+1
					break
				}
			}
			insp, err := eng.Inspect(testFile, line, col, nil)
			if err != nil {
				t.Fatalf("Inspect failed: %v", err)
			}
			if insp != nil && strings.Contains(insp.Markdown, "LEAKED_SECRET") {
				t.Fatalf("Inspect leaked outside file via base_dir=%q:\n%s", tc.baseDir, insp.Markdown)
			}
		})
	}
}

func TestEngineDeeperHelperRelativePathAllowedWhileEscapeBlocked(t *testing.T) {
	parentRaw := t.TempDir()
	parent, err := filepath.EvalSymlinks(parentRaw)
	if err != nil {
		parent = parentRaw
	}
	outsideSecret := filepath.Join(parent, "outside.yaml")
	if err := os.WriteFile(outsideSecret, []byte("- id: 999\n  name: OUTSIDE_SECRET\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ws := filepath.Join(parent, "ws")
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

	write("go.mod", "module example.com/deephelper\n\ngo 1.24\n")
	write("testdata/users.yaml", "- id: 101\n  name: Tanaka\n")
	write("internal/testutil/helper.go", `package testutil

import (
	"database/sql"
	"testing"
	"github.com/go-testfixtures/testfixtures/v3"
)

func LoadUsersFromDeeperHelper(t *testing.T, db *sql.DB) {
	t.Helper()
	_, _ = testfixtures.New(testfixtures.Database(db), testfixtures.Files("../../testdata/users.yaml"))
}

func LoadEscapingHelper(t *testing.T, db *sql.DB) {
	t.Helper()
	_, _ = testfixtures.New(testfixtures.Database(db), testfixtures.Files("../../../outside.yaml"))
}
`)
	rootTestGo := `package app

import (
	"database/sql"
	"testing"
	"example.com/deephelper/internal/testutil"
)

func TestRootCallingDeeperHelper(t *testing.T) {
	var db *sql.DB
	testutil.LoadUsersFromDeeperHelper(t, db)
	testutil.LoadEscapingHelper(t, db)
}
`
	testFile := write("root_test.go", rootTestGo)

	eng := engine.New(ws)
	lines := strings.Split(rootTestGo, "\n")

	// 1. Valid deeper helper relative path ../../testdata/users.yaml succeeds
	var okLine, okCol, badLine, badCol int
	for i, l := range lines {
		if idx := strings.Index(l, "LoadUsersFromDeeperHelper"); idx >= 0 {
			okLine, okCol = i, idx+2
		}
		if idx := strings.Index(l, "LoadEscapingHelper"); idx >= 0 {
			badLine, badCol = i, idx+2
		}
	}
	okRes, err := eng.Inspect(testFile, okLine, okCol, nil)
	if err != nil || okRes == nil || !strings.Contains(okRes.Markdown, "Tanaka") {
		t.Fatalf("expected deeper helper ../../testdata/users.yaml to resolve Tanaka, got res=%+v err=%v", okRes, err)
	}

	// 2. Escaping deeper helper ../../../outside.yaml remains blocked
	badRes, err := eng.Inspect(testFile, badLine, badCol, nil)
	if err != nil {
		t.Fatalf("Inspect on escaping helper failed: %v", err)
	}
	if badRes == nil || strings.Contains(badRes.Markdown, "OUTSIDE_SECRET") || !strings.Contains(badRes.Markdown, "Blocked path") {
		t.Fatalf("expected Blocked path callout without leaking OUTSIDE_SECRET, got res=%+v", badRes)
	}
}

func TestEngineRejectsOversizedGoFile(t *testing.T) {
	ws := t.TempDir()
	bigGo := filepath.Join(ws, "huge_test.go")
	f, err := os.Create(bigGo)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(analyzer.MaxGoFileBytes + 64); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()

	eng := engine.New(ws)
	if _, err := eng.ListFixtures(bigGo, nil); err == nil {
		t.Fatalf("expected error for oversized Go file")
	}
}
