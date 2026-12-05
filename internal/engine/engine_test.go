package engine_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
