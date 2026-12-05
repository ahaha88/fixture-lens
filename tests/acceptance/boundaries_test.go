package acceptance_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestSCEN009_GoplsNonInterferenceOnUnrelatedPositions verifies SCEN-009 (AC-006, UI-004, NFR-004):
// Unrelated Go tokens return null for Hover and Definition, and fixture-lens-lsp does not advertise
// completion/diagnostics providers or publish diagnostics that would interfere with gopls.
func TestSCEN009_GoplsNonInterferenceOnUnrelatedPositions(t *testing.T) {
	testGo := `package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"github.com/go-testfixtures/testfixtures/v3"
)

func TestGoplsNonInterference(t *testing.T) {
	var db *sql.DB
	_, _ = testfixtures.New(
		testfixtures.Database(db),
		testfixtures.Files("testdata/users.yaml"),
	)
	var ctx context.Context
	_ = ctx
	fmt.Println("hello unrelated world")
	err := errors.New("boom")
	if err != nil {
		t.Log(err)
	}
}
`

	ws := newTempWorkspace(t, map[string]string{
		"go.mod": "module example.com/scen009\n\ngo 1.24\n",
		"testdata/users.yaml": `- id: 101
  name: Tanaka
`,
		"noninterference_test.go": testGo,
	})

	testFile := filepath.Join(ws, "noninterference_test.go")
	client := startLSPClient(t, ws)
	initRes := client.initialize(ws)

	// Verify server does not advertise Go completion or diagnostic providers.
	if caps, ok := initRes["capabilities"].(map[string]any); ok {
		if comp, exists := caps["completionProvider"]; exists && comp != nil {
			t.Errorf("fixture-lens-lsp must not advertise completionProvider (interferes with gopls): %v", comp)
		}
		if diag, exists := caps["diagnosticProvider"]; exists && diag != nil {
			t.Errorf("fixture-lens-lsp must not advertise diagnosticProvider (interferes with gopls): %v", diag)
		}
	}

	client.didOpen(testFile, testGo)

	unrelatedTargets := []struct {
		lineFilter string
		token      string
		offset     int
	}{
		{`fmt.Println("hello unrelated world")`, `fmt`, 1},
		{`fmt.Println("hello unrelated world")`, `Println`, 2},
		{`fmt.Println("hello unrelated world")`, `"hello unrelated world"`, 3},
		{`if err != nil`, `err`, 1},
		{`var ctx context.Context`, `Context`, 2},
	}

	for _, tgt := range unrelatedTargets {
		l, c := findTokenPos(t, testGo, tgt.lineFilter, tgt.token)
		if h, raw := client.hover(testFile, l, c+tgt.offset); h != nil {
			t.Errorf("expected null Hover on unrelated token %q (line %d col %d), got %s", tgt.token, l, c+tgt.offset, string(raw))
		}
		if locs, isNull := client.definition(testFile, l, c+tgt.offset); !isNull || len(locs) > 0 {
			t.Errorf("expected null Definition on unrelated token %q (line %d col %d), got isNull=%v locs=%+v", tgt.token, l, c+tgt.offset, isNull, locs)
		}
	}

	// Verify no publishDiagnostics notifications were emitted.
	for _, n := range client.getNotifications() {
		if n.Method == "textDocument/publishDiagnostics" {
			t.Errorf("fixture-lens-lsp must not emit textDocument/publishDiagnostics: %s", string(n.Params))
		}
	}
}

// TestSCEN010_PathTraversalBoundaryAndReadOnlyIntegrity verifies SCEN-010 (AC-006, UI-005, NFR-002, NFR-003):
// Paths escaping the workspace/module boundary (e.g. "../../etc/passwd", "../secret_outside.yaml") are blocked
// without reading target files, and all user files retain identical SHA-256 hashes before and after execution.
func TestSCEN010_PathTraversalBoundaryAndReadOnlyIntegrity(t *testing.T) {
	parentRaw := t.TempDir()
	parentDir, err := filepath.EvalSymlinks(parentRaw)
	if err != nil {
		parentDir = parentRaw
	}

	// Place a real YAML file OUTSIDE the workspace with a unique sentinel string.
	outsideSecretPath := filepath.Join(parentDir, "secret_outside.yaml")
	outsideContent := "- id: 999\n  secret: TOP_SECRET_SENTINEL_99999\n"
	if err := os.WriteFile(outsideSecretPath, []byte(outsideContent), 0o644); err != nil {
		t.Fatalf("write outside secret: %v", err)
	}

	ws := filepath.Join(parentDir, "workspace")
	secTestGo := `package app

import (
	"database/sql"
	"testing"

	"github.com/go-testfixtures/testfixtures/v3"
)

func TestBoundarySecurity(t *testing.T) {
	var db *sql.DB
	_, _ = testfixtures.New(
		testfixtures.Database(db),
		testfixtures.Files("../../etc/passwd"),
		testfixtures.Files("../secret_outside.yaml"),
		testfixtures.Files("testdata/users.yaml"),
	)
}
`
	files := map[string]string{
		"go.mod":             "module example.com/scen010\n\ngo 1.24\n",
		".fixture-lens.yaml": "max_rows: 10\n",
		"testdata/users.yaml": `- id: 101
  name: Tanaka
`,
		"security_test.go": secTestGo,
	}
	for rel, content := range files {
		full := filepath.Join(ws, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(full), err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}

	// Snapshot SHA-256 hashes of every file before running CLI and LSP.
	trackedFiles := []string{
		outsideSecretPath,
		filepath.Join(ws, "go.mod"),
		filepath.Join(ws, ".fixture-lens.yaml"),
		filepath.Join(ws, "testdata", "users.yaml"),
		filepath.Join(ws, "security_test.go"),
	}
	beforeHashes := make(map[string]string, len(trackedFiles))
	for _, p := range trackedFiles {
		beforeHashes[p] = sha256File(t, p)
	}

	// 1. CLI list-fixtures must block traversal paths and still list healthy users.yaml without leaking outside data.
	listOut, listErr, err := runCLI(t, ws, "list-fixtures", "--file", "security_test.go", "--format", "markdown")
	if err != nil {
		t.Fatalf("CLI list-fixtures failed on file containing blocked paths: %v\nstderr:\n%s\nstdout:\n%s", err, listErr, listOut)
	}
	if strings.Contains(listOut, "TOP_SECRET_SENTINEL_99999") || strings.Contains(listOut, "root:") {
		t.Fatalf("CLI leaked out-of-workspace file contents:\n%s", listOut)
	}
	if !strings.Contains(listOut, "users") {
		t.Errorf("CLI should still report valid in-workspace table 'users':\n%s", listOut)
	}

	// 2. CLI inspect on "../secret_outside.yaml" must never leak outside file content.
	secLine, secCol := findTokenPos(t, secTestGo, `Files("../secret_outside.yaml")`, `../secret_outside.yaml`)
	inspectOut, _, _ := runCLI(t, ws,
		"inspect",
		"--file", "security_test.go",
		"--line", strconv.Itoa(secLine+1),
		"--col", strconv.Itoa(secCol+4),
		"--format", "markdown",
	)
	if strings.Contains(inspectOut, "TOP_SECRET_SENTINEL_99999") {
		t.Fatalf("CLI inspect leaked out-of-workspace sentinel:\n%s", inspectOut)
	}

	// 3. LSP Hover & Definition on traversal paths vs valid path.
	testFile := filepath.Join(ws, "security_test.go")
	client := startLSPClient(t, ws)
	client.initialize(ws)
	client.didOpen(testFile, secTestGo)

	// Hover on "../../etc/passwd" -> boundary blocked warning callout (UI-005, NFR-003)
	etcLine, etcCol := findTokenPos(t, secTestGo, `Files("../../etc/passwd")`, `../../etc/passwd`)
	etcHover, etcRaw := client.hover(testFile, etcLine, etcCol+4)
	if etcHover == nil {
		t.Fatalf("expected boundary warning Hover on ../../etc/passwd, got nil (raw=%s)", string(etcRaw))
	}
	etcMD := etcHover.Contents.Value
	if strings.Contains(etcMD, "root:") {
		t.Fatalf("LSP Hover leaked /etc/passwd contents:\n%s", etcMD)
	}
	if !strings.Contains(etcMD, "Blocked path") || !strings.Contains(etcMD, "../../etc/passwd") || !strings.Contains(etcMD, "outside workspace/module boundary") {
		t.Errorf("expected boundary warning callout for ../../etc/passwd (ui-contract.md §2.4), got:\n%s", etcMD)
	}

	// Hover on "../secret_outside.yaml" -> blocked, never leaks sentinel
	outHover, outRaw := client.hover(testFile, secLine, secCol+4)
	if outHover == nil {
		t.Fatalf("expected boundary warning Hover on ../secret_outside.yaml, got nil (raw=%s)", string(outRaw))
	}
	if strings.Contains(outHover.Contents.Value, "TOP_SECRET_SENTINEL_99999") {
		t.Fatalf("LSP Hover leaked out-of-workspace secret_outside.yaml:\n%s", outHover.Contents.Value)
	}
	if !strings.Contains(outHover.Contents.Value, "Blocked path") {
		t.Errorf("expected 'Blocked path' callout on ../secret_outside.yaml, got:\n%s", outHover.Contents.Value)
	}

	// Definition on traversal paths -> null
	if locs, isNull := client.definition(testFile, etcLine, etcCol+4); !isNull || len(locs) > 0 {
		t.Errorf("expected null Definition for ../../etc/passwd, got isNull=%v locs=%+v", isNull, locs)
	}
	if locs, isNull := client.definition(testFile, secLine, secCol+4); !isNull || len(locs) > 0 {
		t.Errorf("expected null Definition for ../secret_outside.yaml, got isNull=%v locs=%+v", isNull, locs)
	}

	// Valid in-workspace path still works
	okLine, okCol := findTokenPos(t, secTestGo, `Files("testdata/users.yaml")`, `testdata/users.yaml`)
	okHover, okRaw := client.hover(testFile, okLine, okCol+4)
	if okHover == nil || !strings.Contains(okHover.Contents.Value, "Tanaka") {
		t.Errorf("expected valid in-workspace users.yaml hover to succeed, got raw=%s", string(okRaw))
	}

	client.shutdownAndClose()

	// 4. Verify SHA-256 read-only immutability of all files (NFR-002).
	for _, p := range trackedFiles {
		after := sha256File(t, p)
		if after != beforeHashes[p] {
			t.Errorf("file %s was modified! sha256 before=%s after=%s", p, beforeHashes[p], after)
		}
	}
}

// TestSCEN011_ResilienceBrokenYAMLTplSyntaxErrorAndCyclicHelper verifies SCEN-011 (AC-006, UI-005, NFR-006):
// Broken YAML syntax, Go template directives ({{ ... }}), Go syntax errors, and mutually cyclic helpers
// are safely skipped without crashing CLI or LSP, healthy fixtures remain usable, and Hover appends skip callouts.
func TestSCEN011_ResilienceBrokenYAMLTplSyntaxErrorAndCyclicHelper(t *testing.T) {
	resilienceTestGo := `package app

import (
	"database/sql"
	"testing"

	"example.com/scen011/internal/cyclea"
	"github.com/go-testfixtures/testfixtures/v3"
)

func TestResilience(t *testing.T) {
	var db *sql.DB
	_, _ = testfixtures.New(
		testfixtures.Database(db),
		testfixtures.Directory("testdata/mixed"),
	)
	cyclea.SetupA(t, db)
	uid := 101
	_ = uid
}
`
	brokenSyntaxGo := `package app

import "testing"

func TestBrokenSyntax(t *testing.T) {
	x := (
`

	ws := newTempWorkspace(t, map[string]string{
		"go.mod": "module example.com/scen011\n\ngo 1.24\n",
		"testdata/mixed/users.yaml": `- id: 101
  name: Tanaka
- id: 102
  name: Sato
`,
		"testdata/mixed/broken.yaml": `- id: 1
  name: ok
- id: 2
  bad: [unclosed
`,
		"testdata/mixed/templated.yaml": `- id: 1
  created_at: {{ .Now }}
  {{ if .Active }}
  status: active
  {{ end }}
`,
		"internal/cyclea/a.go": `package cyclea

import (
	"database/sql"
	"testing"

	"example.com/scen011/internal/cycleb"
	"github.com/go-testfixtures/testfixtures/v3"
)

func SetupA(t *testing.T, db *sql.DB) {
	t.Helper()
	_, _ = testfixtures.New(
		testfixtures.Database(db),
		testfixtures.Files("testdata/mixed/users.yaml"),
	)
	cycleb.SetupB(t, db)
}
`,
		"internal/cycleb/b.go": `package cycleb

import (
	"database/sql"
	"testing"

	"example.com/scen011/internal/cyclea"
)

func SetupB(t *testing.T, db *sql.DB) {
	t.Helper()
	cyclea.SetupA(t, db)
}
`,
		"resilience_test.go":    resilienceTestGo,
		"broken_syntax_test.go": brokenSyntaxGo,
	})

	// 1. CLI list-fixtures on resilience_test.go succeeds and reports healthy users (2 rows)
	listOut, listErr, err := runCLI(t, ws, "list-fixtures", "--file", "resilience_test.go", "--format", "markdown")
	if err != nil {
		t.Fatalf("CLI list-fixtures crashed/failed on resilience_test.go: %v\nstderr:\n%s\nstdout:\n%s", err, listErr, listOut)
	}
	if !strings.Contains(listOut, "users") || !strings.Contains(listOut, "2") {
		t.Errorf("CLI list-fixtures should still report healthy table users (2 rows):\n%s", listOut)
	}

	// 2. CLI inspect on 101 still finds healthy users row
	idLine, idCol := findTokenPos(t, resilienceTestGo, `uid := 101`, `101`)
	inspOut, inspErr, err := runCLI(t, ws,
		"inspect",
		"--file", "resilience_test.go",
		"--line", strconv.Itoa(idLine+1),
		"--col", strconv.Itoa(idCol+1),
		"--format", "markdown",
	)
	if err != nil {
		t.Fatalf("CLI inspect failed on resilience_test.go: %v\nstderr:\n%s\nstdout:\n%s", err, inspErr, inspOut)
	}
	if !strings.Contains(inspOut, "Tanaka") {
		t.Errorf("CLI inspect should still resolve healthy record Tanaka:\n%s", inspOut)
	}

	// 3. CLI on Go syntax-error file must not panic (graceful skip / error without crash stack trace)
	_, synErr, _ := runCLI(t, ws, "list-fixtures", "--file", "broken_syntax_test.go", "--format", "markdown")
	if strings.Contains(synErr, "panic:") {
		t.Fatalf("CLI panicked on broken Go syntax file:\n%s", synErr)
	}

	// 4. LSP session: handle mixed broken/template YAML, cyclic helper, and Go syntax error without crashing
	resFile := filepath.Join(ws, "resilience_test.go")
	synFile := filepath.Join(ws, "broken_syntax_test.go")
	client := startLSPClient(t, ws)
	client.initialize(ws)
	client.didOpen(resFile, resilienceTestGo)
	client.didOpen(synFile, brokenSyntaxGo)

	// Hover on Directory("testdata/mixed") -> healthy users table + skip warning callout for broken.yaml
	dirLine, dirCol := findTokenPos(t, resilienceTestGo, `Directory("testdata/mixed")`, `testdata/mixed`)
	dirHover, dirRaw := client.hover(resFile, dirLine, dirCol+4)
	if dirHover == nil {
		t.Fatalf("expected Hover on testdata/mixed, got nil (raw=%s)", string(dirRaw))
	}
	dirMD := dirHover.Contents.Value
	if !strings.Contains(dirMD, "users") || !strings.Contains(dirMD, "Tanaka") {
		t.Errorf("expected healthy users table rendered in Hover for testdata/mixed:\n%s", dirMD)
	}
	if !strings.Contains(dirMD, "Skipped") || !strings.Contains(dirMD, "broken.yaml") {
		t.Errorf("expected skip warning callout mentioning broken.yaml at end of Hover:\n%s", dirMD)
	}

	// Hover on cyclic helper cyclea.SetupA -> terminates cleanly without infinite recursion and shows users
	cycLine, cycCol := findTokenPos(t, resilienceTestGo, `cyclea.SetupA(t, db)`, `SetupA`)
	cycHover, cycRaw := client.hover(resFile, cycLine, cycCol+2)
	if cycHover == nil || !strings.Contains(cycHover.Contents.Value, "users") {
		t.Errorf("expected cyclic helper SetupA Hover to terminate and display users, got raw=%s", string(cycRaw))
	}

	// InlayHint on resilience_test.go -> Directory("testdata/mixed") has partial-skip marker " ⚠"
	hints := client.inlayHint(resFile, 0, len(strings.Split(resilienceTestGo, "\n")))
	foundDirHint := false
	for _, h := range hints {
		if h.Position.Line == dirLine {
			foundDirHint = true
			lbl := strings.TrimSpace(h.LabelText(t))
			if !strings.Contains(lbl, "users(2)") || !strings.HasSuffix(lbl, " ⚠") {
				t.Errorf("expected partial-skip inlayHint 'users(2) ⚠' on testdata/mixed line, got %q", lbl)
			}
		}
	}
	if !foundDirHint {
		t.Errorf("expected inlayHint on testdata/mixed line %d, got %+v", dirLine, hints)
	}

	// Definition on 101 -> still jumps to testdata/mixed/users.yaml line 0
	locs, isNull := client.definition(resFile, idLine, idCol)
	if isNull || len(locs) == 0 {
		t.Fatalf("expected Definition on 101 to resolve to healthy users.yaml, got isNull=%v locs=%+v", isNull, locs)
	}
	wantUsers := filepath.Join(ws, "testdata", "mixed", "users.yaml")
	if got := uriToPath(t, locs[0].URI); got != wantUsers || locs[0].Range.Start.Line != 0 {
		t.Errorf("expected Definition -> %s:0, got %s:%d", wantUsers, got, locs[0].Range.Start.Line)
	}

	// Requests against broken_syntax_test.go must not crash the LSP server
	_, _ = client.hover(synFile, 4, 2)
	_ = client.inlayHint(synFile, 0, 10)
	_, _ = client.definition(synFile, 4, 2)

	// Prove LSP server is still alive and responsive after syntax-error file
	aliveHover, aliveRaw := client.hover(resFile, idLine, idCol)
	if aliveHover == nil || !strings.Contains(aliveHover.Contents.Value, "Tanaka") {
		t.Fatalf("LSP server became unresponsive after syntax-error Go file (raw=%s)", string(aliveRaw))
	}
}
