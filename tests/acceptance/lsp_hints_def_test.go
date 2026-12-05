package acceptance_test

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func makeRowsYAML(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "- id: %d\n  name: item_%d\n", i, i)
	}
	return b.String()
}

// TestSCEN006_InlayHintsFormattingAndEdgeCases verifies SCEN-006 (AC-004, REQ-005):
// textDocument/inlayHint returns "{table}({count})" summaries with paddingLeft=true at fixture load lines
// (including helper calls), truncates 5+ tables with ", +N tables", appends " ⚠" on partial skip,
// and emits nothing for 0-row fixtures or unrelated Go lines.
func TestSCEN006_InlayHintsFormattingAndEdgeCases(t *testing.T) {
	hintsTestGo := `package app

import (
	"database/sql"
	"fmt"
	"testing"

	"example.com/scen006/internal/testutil"
	"github.com/go-testfixtures/testfixtures/v3"
)

func TestInlayHints(t *testing.T) {
	var db *sql.DB
	x := 42
	fmt.Println(x)
	_, _ = testfixtures.New(
		testfixtures.Database(db),
		testfixtures.Directory("testdata/two"),
		testfixtures.Directory("testdata/many"),
		testfixtures.Files("testdata/two/users.yaml", "testdata/broken.yaml"),
		testfixtures.Files("testdata/empty.yaml"),
	)
	testutil.SetupTwoFixtures(t, db)
}
`

	ws := newTempWorkspace(t, map[string]string{
		"go.mod":                   "module example.com/scen006\n\ngo 1.24\n",
		"testdata/two/users.yaml":  makeRowsYAML(5),
		"testdata/two/scores.yaml": makeRowsYAML(6),
		"testdata/many/audit_logs.yaml": makeRowsYAML(2),
		"testdata/many/coupons.yaml":    makeRowsYAML(3),
		"testdata/many/orders.yaml":     makeRowsYAML(3),
		"testdata/many/scores.yaml":     makeRowsYAML(6),
		"testdata/many/tags.yaml":       makeRowsYAML(1),
		"testdata/many/users.yaml":      makeRowsYAML(5),
		"testdata/broken.yaml": `- id: 1
  name: ok
- id: 2
  bad: [unclosed
`,
		"testdata/empty.yaml": "[]\n",
		"internal/testutil/fixtures.go": `package testutil

import (
	"database/sql"
	"testing"

	"github.com/go-testfixtures/testfixtures/v3"
)

func SetupTwoFixtures(t *testing.T, db *sql.DB) {
	t.Helper()
	_, _ = testfixtures.New(
		testfixtures.Database(db),
		testfixtures.Directory("testdata/two"),
	)
}
`,
		"hints_test.go": hintsTestGo,
	})

	testFile := filepath.Join(ws, "hints_test.go")
	client := startLSPClient(t, ws)
	client.initialize(ws)
	client.didOpen(testFile, hintsTestGo)

	totalLines := len(strings.Split(hintsTestGo, "\n"))
	hints := client.inlayHint(testFile, 0, totalLines)

	byLine := make(map[int][]lspInlayHint)
	for _, h := range hints {
		byLine[h.Position.Line] = append(byLine[h.Position.Line], h)
		if h.PaddingLeft == nil || !*h.PaddingLeft {
			t.Errorf("inlayHint at line %d (%q) must have paddingLeft=true", h.Position.Line, h.LabelText(t))
		}
		if h.PaddingRight != nil && *h.PaddingRight {
			t.Errorf("inlayHint at line %d (%q) must have paddingRight=false", h.Position.Line, h.LabelText(t))
		}
	}

	// 1. Standard Directory("testdata/two") line
	twoLine, _ := findTokenPos(t, hintsTestGo, `Directory("testdata/two")`, `Directory`)
	twoHints := byLine[twoLine]
	if len(twoHints) != 1 {
		t.Fatalf("expected 1 inlayHint on Directory(testdata/two) line %d, got %d (all=%+v)", twoLine, len(twoHints), hints)
	}
	twoLabel := strings.TrimSpace(twoHints[0].LabelText(t))
	if twoLabel != "scores(6), users(5)" && twoLabel != "users(5), scores(6)" {
		t.Errorf("unexpected inlayHint label on testdata/two line: got %q, want 'scores(6), users(5)'", twoLabel)
	}

	// 2. Helper call line: testutil.SetupTwoFixtures(t, db)
	helperLine, _ := findTokenPos(t, hintsTestGo, `testutil.SetupTwoFixtures(t, db)`, `SetupTwoFixtures`)
	helperHints := byLine[helperLine]
	if len(helperHints) != 1 {
		t.Fatalf("expected 1 inlayHint on helper line %d, got %d (all=%+v)", helperLine, len(helperHints), hints)
	}
	helperLabel := strings.TrimSpace(helperHints[0].LabelText(t))
	if helperLabel != "scores(6), users(5)" && helperLabel != "users(5), scores(6)" {
		t.Errorf("unexpected inlayHint label on helper line: got %q, want 'scores(6), users(5)'", helperLabel)
	}

	// 3. 6-table Directory("testdata/many") line: first 4 tables + ", +2 tables"
	manyLine, _ := findTokenPos(t, hintsTestGo, `Directory("testdata/many")`, `Directory`)
	manyHints := byLine[manyLine]
	if len(manyHints) != 1 {
		t.Fatalf("expected 1 inlayHint on 6-table line %d, got %d", manyLine, len(manyHints))
	}
	manyLabel := strings.TrimSpace(manyHints[0].LabelText(t))
	wantMany := "audit_logs(2), coupons(3), orders(3), scores(6), +2 tables"
	if manyLabel != wantMany {
		t.Errorf("unexpected inlayHint label for 6 tables: got %q, want %q", manyLabel, wantMany)
	}

	// 4. Partial skip line: healthy users(5) + broken.yaml -> ends with " ⚠"
	partialLine, _ := findTokenPos(t, hintsTestGo, `testdata/broken.yaml`, `Files`)
	partialHints := byLine[partialLine]
	if len(partialHints) != 1 {
		t.Fatalf("expected 1 inlayHint on partial-skip line %d, got %d", partialLine, len(partialHints))
	}
	partialLabel := strings.TrimSpace(partialHints[0].LabelText(t))
	if partialLabel != "users(5) ⚠" {
		t.Errorf("unexpected inlayHint label for partial skip: got %q, want %q", partialLabel, "users(5) ⚠")
	}

	// 5. Empty fixture line -> 0 hints
	emptyLine, _ := findTokenPos(t, hintsTestGo, `testdata/empty.yaml`, `Files`)
	if len(byLine[emptyLine]) != 0 {
		t.Errorf("expected 0 inlayHints on empty fixture line %d, got %+v", emptyLine, byLine[emptyLine])
	}

	// 6. Unrelated Go lines -> 0 hints
	normalLine1, _ := findTokenPos(t, hintsTestGo, `x := 42`, `x`)
	normalLine2, _ := findTokenPos(t, hintsTestGo, `fmt.Println(x)`, `Println`)
	if len(byLine[normalLine1]) != 0 || len(byLine[normalLine2]) != 0 {
		t.Errorf("expected 0 inlayHints on unrelated Go lines %d and %d, got %+v / %+v",
			normalLine1, normalLine2, byLine[normalLine1], byLine[normalLine2])
	}
}

// TestSCEN007_DefinitionOnPathsMultiTableAndHelpers verifies SCEN-007 (AC-005, UI-003, REQ-006):
// textDocument/definition jumps from single YAML paths (line 0), directories ([]Location sorted by path, line 0),
// FilesMultiTables (exact 0-based table-key line numbers), and cross-package helper calls ([]Location sorted by path).
func TestSCEN007_DefinitionOnPathsMultiTableAndHelpers(t *testing.T) {
	multiYAML := `# Multi-table fixture
orders:
  - id: 1
    total: 100

users:
  - id: 101
    name: Tanaka
`
	// Verify our fixture's exact 0-based table key lines: orders=1, users=5
	if ordersL, _ := findTokenPos(t, multiYAML, "orders:", "orders:"); ordersL != 1 {
		t.Fatalf("test fixture bug: orders: line=%d, want 1", ordersL)
	}
	if usersL, _ := findTokenPos(t, multiYAML, "users:", "users:"); usersL != 5 {
		t.Fatalf("test fixture bug: users: line=%d, want 5", usersL)
	}

	defTestGo := `package app

import (
	"database/sql"
	"testing"

	"example.com/scen007/internal/testutil"
	"github.com/go-testfixtures/testfixtures/v3"
)

func TestDefinitionPaths(t *testing.T) {
	var db *sql.DB
	_, _ = testfixtures.New(
		testfixtures.Database(db),
		testfixtures.Files("testdata/single/users.yaml"),
		testfixtures.Directory("testdata/dir"),
		testfixtures.FilesMultiTables("testdata/multi/bundle.yaml"),
	)
	testutil.SetupDirFixtures(t, db)
}
`

	ws := newTempWorkspace(t, map[string]string{
		"go.mod": "module example.com/scen007\n\ngo 1.24\n",
		"testdata/single/users.yaml": `- id: 101
  name: Tanaka
`,
		"testdata/dir/beta.yaml": `- id: 2
  name: Beta
`,
		"testdata/dir/alpha.yaml": `- id: 1
  name: Alpha
`,
		"testdata/multi/bundle.yaml": multiYAML,
		"internal/testutil/fixtures.go": `package testutil

import (
	"database/sql"
	"testing"

	"github.com/go-testfixtures/testfixtures/v3"
)

func SetupDirFixtures(t *testing.T, db *sql.DB) {
	t.Helper()
	_, _ = testfixtures.New(
		testfixtures.Database(db),
		testfixtures.Directory("testdata/dir"),
	)
}
`,
		"def_paths_test.go": defTestGo,
	})

	testFile := filepath.Join(ws, "def_paths_test.go")
	client := startLSPClient(t, ws)
	client.initialize(ws)
	client.didOpen(testFile, defTestGo)

	// 1. Single YAML file path -> line 0
	l, c := findTokenPos(t, defTestGo, `Files("testdata/single/users.yaml")`, `testdata/single/users.yaml`)
	locs, isNull := client.definition(testFile, l, c+4)
	if isNull || len(locs) != 1 {
		t.Fatalf("expected 1 Location for single YAML path, got isNull=%v locs=%+v", isNull, locs)
	}
	wantSingle := filepath.Join(ws, "testdata", "single", "users.yaml")
	if got := uriToPath(t, locs[0].URI); got != wantSingle {
		t.Errorf("single YAML definition path = %q, want %q", got, wantSingle)
	}
	if locs[0].Range.Start.Line != 0 {
		t.Errorf("single YAML definition line = %d, want 0", locs[0].Range.Start.Line)
	}

	// 2. Directory path -> []Location in alphabetical path order, each line 0
	l, c = findTokenPos(t, defTestGo, `Directory("testdata/dir")`, `testdata/dir`)
	locs, isNull = client.definition(testFile, l, c+4)
	if isNull || len(locs) != 2 {
		t.Fatalf("expected 2 Locations for Directory(testdata/dir), got isNull=%v locs=%+v", isNull, locs)
	}
	wantAlpha := filepath.Join(ws, "testdata", "dir", "alpha.yaml")
	wantBeta := filepath.Join(ws, "testdata", "dir", "beta.yaml")
	if uriToPath(t, locs[0].URI) != wantAlpha || locs[0].Range.Start.Line != 0 ||
		uriToPath(t, locs[1].URI) != wantBeta || locs[1].Range.Start.Line != 0 {
		t.Errorf("expected sorted dir locations [%s:0, %s:0], got [%s:%d, %s:%d]",
			wantAlpha, wantBeta,
			uriToPath(t, locs[0].URI), locs[0].Range.Start.Line,
			uriToPath(t, locs[1].URI), locs[1].Range.Start.Line)
	}

	// 3. FilesMultiTables path -> exact 0-based lines for `orders:` (1) and `users:` (5)
	l, c = findTokenPos(t, defTestGo, `FilesMultiTables("testdata/multi/bundle.yaml")`, `testdata/multi/bundle.yaml`)
	locs, isNull = client.definition(testFile, l, c+4)
	if isNull || len(locs) != 2 {
		t.Fatalf("expected 2 Locations for FilesMultiTables, got isNull=%v locs=%+v", isNull, locs)
	}
	wantMulti := filepath.Join(ws, "testdata", "multi", "bundle.yaml")
	var gotLines []int
	for _, loc := range locs {
		if got := uriToPath(t, loc.URI); got != wantMulti {
			t.Errorf("FilesMultiTables URI = %q, want %q", got, wantMulti)
		}
		gotLines = append(gotLines, loc.Range.Start.Line)
	}
	sort.Ints(gotLines)
	if gotLines[0] != 1 || gotLines[1] != 5 {
		t.Errorf("FilesMultiTables 0-based table key lines = %v, want [1 5]", gotLines)
	}

	// 4. Cross-package helper call -> []Location for resolved dir files in alphabetical order
	l, c = findTokenPos(t, defTestGo, `testutil.SetupDirFixtures(t, db)`, `SetupDirFixtures`)
	locs, isNull = client.definition(testFile, l, c+2)
	if isNull || len(locs) != 2 {
		t.Fatalf("expected 2 Locations for helper call SetupDirFixtures, got isNull=%v locs=%+v", isNull, locs)
	}
	if uriToPath(t, locs[0].URI) != wantAlpha || locs[0].Range.Start.Line != 0 ||
		uriToPath(t, locs[1].URI) != wantBeta || locs[1].Range.Start.Line != 0 {
		t.Errorf("expected helper locations [%s:0, %s:0], got [%s:%d, %s:%d]",
			wantAlpha, wantBeta,
			uriToPath(t, locs[0].URI), locs[0].Range.Start.Line,
			uriToPath(t, locs[1].URI), locs[1].Range.Start.Line)
	}
}

// TestSCEN008_DefinitionOnValueLiteralsSingleAndMultiple verifies SCEN-008 (AC-005, UI-003, REQ-006):
// textDocument/definition on value literals returns the exact 0-based YAML record start line (single Location or []Location).
func TestSCEN008_DefinitionOnValueLiteralsSingleAndMultiple(t *testing.T) {
	// Exact 0-based lines:
	// 0: - id: 101 (admin)
	// 4: - id: 102 (member)
	// 8: - id: 103 (Alice, member)
	usersYAML := `- id: 101
  name: Tanaka
  role: admin

- id: 102
  name: Sato
  role: member

- id: 103
  name: Alice
  role: member
`
	if l, _ := findTokenPos(t, usersYAML, "- id: 102", "- id: 102"); l != 4 {
		t.Fatalf("test fixture bug: - id: 102 line=%d, want 4", l)
	}
	if l, _ := findTokenPos(t, usersYAML, "- id: 103", "- id: 103"); l != 8 {
		t.Fatalf("test fixture bug: - id: 103 line=%d, want 8", l)
	}

	defValTestGo := `package app

import (
	"database/sql"
	"testing"

	"github.com/go-testfixtures/testfixtures/v3"
)

func TestDefinitionValues(t *testing.T) {
	var db *sql.DB
	_, _ = testfixtures.New(
		testfixtures.Database(db),
		testfixtures.Directory("testdata/fixtures"),
	)
	singleID := 103
	sharedRole := "member"
	_, _ = singleID, sharedRole
}
`

	ws := newTempWorkspace(t, map[string]string{
		"go.mod":                       "module example.com/scen008\n\ngo 1.24\n",
		"testdata/fixtures/users.yaml": usersYAML,
		"def_values_test.go":           defValTestGo,
	})

	testFile := filepath.Join(ws, "def_values_test.go")
	wantUsersPath := filepath.Join(ws, "testdata", "fixtures", "users.yaml")

	client := startLSPClient(t, ws)
	client.initialize(ws)
	client.didOpen(testFile, defValTestGo)

	// 1. Single-match literal `103` -> users.yaml line 8 (0-based)
	l, c := findTokenPos(t, defValTestGo, `singleID := 103`, `103`)
	locs, isNull := client.definition(testFile, l, c)
	if isNull || len(locs) != 1 {
		t.Fatalf("expected 1 Location for 103, got isNull=%v locs=%+v", isNull, locs)
	}
	if got := uriToPath(t, locs[0].URI); got != wantUsersPath {
		t.Errorf("definition URI for 103 = %q, want %q", got, wantUsersPath)
	}
	if locs[0].Range.Start.Line != 8 {
		t.Errorf("definition 0-based line for 103 = %d, want 8", locs[0].Range.Start.Line)
	}

	// 2. Multi-match literal `"member"` -> users.yaml lines 4 and 8 (0-based)
	l, c = findTokenPos(t, defValTestGo, `sharedRole := "member"`, `"member"`)
	locs, isNull = client.definition(testFile, l, c+2)
	if isNull || len(locs) != 2 {
		t.Fatalf("expected 2 Locations for \"member\", got isNull=%v locs=%+v", isNull, locs)
	}
	var lines []int
	for _, loc := range locs {
		if got := uriToPath(t, loc.URI); got != wantUsersPath {
			t.Errorf("definition URI for \"member\" = %q, want %q", got, wantUsersPath)
		}
		lines = append(lines, loc.Range.Start.Line)
	}
	sort.Ints(lines)
	if lines[0] != 4 || lines[1] != 8 {
		t.Errorf("definition 0-based lines for \"member\" = %v, want [4 8]", lines)
	}
}
