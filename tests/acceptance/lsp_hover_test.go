package acceptance_test

import (
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestSCEN003_HoverPathAndHelperFormatting verifies SCEN-003 (AC-002, UI-001, REQ-003, REQ-007):
// Hovering fixture path strings and cross-package helper calls returns Markdown tables with hidden_columns excluded,
// cell values normalized/escaped, max_rows truncation ("... (+N more rows)"), empty-fixture notice, and helper trace.
func TestSCEN003_HoverPathAndHelperFormatting(t *testing.T) {
	longVal := strings.Repeat("a", 75)
	expectedTrunc := strings.Repeat("a", 64) + "…"

	usersYAML := `- id: 101
  name: "Alpha | Beta"
  bio: "line1\nline2"
  note: "use ` + "`cmd`" + `"
  extra: null
  created_at: "2026-01-01"
  updated_at: "2026-01-02"
  deleted_at: null
  secret_token: "top-secret"

- id: 102
  name: "Sato"
  bio: "` + longVal + `"
  note: "normal"
  extra: "ok"
  created_at: "2026-01-01"
  updated_at: "2026-01-02"
  deleted_at: null
  secret_token: "top-secret-2"

- id: 103
  name: "Alice"
  bio: "short"
  note: "third"
  extra: "ok"
  created_at: "2026-01-01"
  updated_at: "2026-01-02"
  deleted_at: null
  secret_token: "top-secret-3"

- id: 104
  name: "Fourth"
  bio: "hidden-by-max-rows"
  note: "row4"
  extra: "ok"
  created_at: "2026-01-01"
  updated_at: "2026-01-02"
  deleted_at: null
  secret_token: "top-secret-4"

- id: 105
  name: "Fifth"
  bio: "hidden-by-max-rows"
  note: "row5"
  extra: "ok"
  created_at: "2026-01-01"
  updated_at: "2026-01-02"
  deleted_at: null
  secret_token: "top-secret-5"
`

	orderTestGo := `package app

import (
	"database/sql"
	"testing"

	"example.com/scen003/internal/testutil"
	"github.com/go-testfixtures/testfixtures/v3"
)

func TestPathAndHelperHover(t *testing.T) {
	var db *sql.DB
	_, _ = testfixtures.New(
		testfixtures.Database(db),
		testfixtures.Files("testdata/fixtures/users.yaml"),
		testfixtures.Files("testdata/fixtures/empty_table.yaml"),
	)
	testutil.SetupBaseFixtures(t, db)
}
`

	ws := newTempWorkspace(t, map[string]string{
		"go.mod": "module example.com/scen003\n\ngo 1.24\n",
		".fixture-lens.yaml": `hidden_columns:
  - created_at
  - updated_at
  - deleted_at
  - secret_token
max_rows: 3
`,
		"testdata/fixtures/users.yaml":       usersYAML,
		"testdata/fixtures/empty_table.yaml": "[]\n",
		"internal/testutil/fixtures.go": `package testutil

import (
	"database/sql"
	"testing"

	"github.com/go-testfixtures/testfixtures/v3"
)

func SetupBaseFixtures(t *testing.T, db *sql.DB) {
	t.Helper()
	_, _ = testfixtures.New(
		testfixtures.Database(db),
		testfixtures.Files("testdata/fixtures/users.yaml"),
	)
}
`,
		"order_test.go": orderTestGo,
	})

	testFile := filepath.Join(ws, "order_test.go")
	client := startLSPClient(t, ws)
	client.initialize(ws)
	client.didOpen(testFile, orderTestGo)

	// 1. Direct path hover on users.yaml
	uLine, uCol := findTokenPos(t, orderTestGo, `Files("testdata/fixtures/users.yaml")`, `testdata/fixtures/users.yaml`)
	hover, raw := client.hover(testFile, uLine, uCol+4)
	if hover == nil {
		t.Fatalf("expected hover on users.yaml path, got nil (raw=%s)", string(raw))
	}
	if hover.Contents.Kind != "markdown" {
		t.Errorf("expected hover contents.kind=markdown, got %q", hover.Contents.Kind)
	}
	md := hover.Contents.Value
	if !strings.Contains(md, "users") || !strings.Contains(md, "(5 rows)") {
		t.Errorf("expected table name 'users' and total '(5 rows)' in hover markdown:\n%s", md)
	}
	if !strings.Contains(md, "testdata/fixtures/users.yaml") {
		t.Errorf("expected relative file path in hover markdown:\n%s", md)
	}
	if !strings.Contains(md, "... (+2 more rows)") {
		t.Errorf("expected truncation marker '... (+2 more rows)' in hover markdown:\n%s", md)
	}

	tables := parseMarkdownTables(md)
	if len(tables) == 0 {
		t.Fatalf("expected GFM Markdown table in hover output:\n%s", md)
	}
	tbl := tables[0]
	if len(tbl.Rows) != 3 {
		t.Errorf("expected max_rows=3 rows in GFM table, got %d:\n%s", len(tbl.Rows), md)
	}
	for _, hidden := range []string{"created_at", "updated_at", "deleted_at", "secret_token"} {
		for _, hdr := range tbl.Headers {
			if hdr == hidden {
				t.Errorf("hidden column %q must not appear in table headers %v", hidden, tbl.Headers)
			}
		}
	}
	for i, row := range tbl.Rows {
		if len(row) != len(tbl.Headers) {
			t.Errorf("GFM row %d has %d columns, want %d (cell escaping/newline broke table?): row=%v", i, len(row), len(tbl.Headers), row)
		}
	}
	// Cell normalization & escaping checks (ui-contract.md §2.3)
	if !strings.Contains(md, `Alpha \| Beta`) {
		t.Errorf("expected pipe escaped as 'Alpha \\| Beta' in hover markdown:\n%s", md)
	}
	if !strings.Contains(md, "line1 line2") {
		t.Errorf("expected newline normalized to single space 'line1 line2' in hover markdown:\n%s", md)
	}
	if !strings.Contains(md, "use \\`cmd\\`") {
		t.Errorf("expected backtick escaped as 'use \\`cmd\\`' in hover markdown:\n%s", md)
	}
	if !strings.Contains(md, "_null_") {
		t.Errorf("expected null value rendered as '_null_' in hover markdown:\n%s", md)
	}
	if !strings.Contains(md, expectedTrunc) || strings.Contains(md, strings.Repeat("a", 65)) {
		t.Errorf("expected >64-char cell truncated to 64 chars + '…' (%q) in hover markdown:\n%s", expectedTrunc, md)
	}

	// 2. Empty fixture path hover
	eLine, eCol := findTokenPos(t, orderTestGo, `Files("testdata/fixtures/empty_table.yaml")`, `testdata/fixtures/empty_table.yaml`)
	emptyHover, emptyRaw := client.hover(testFile, eLine, eCol+4)
	if emptyHover == nil {
		t.Fatalf("expected hover on empty_table.yaml, got nil (raw=%s)", string(emptyRaw))
	}
	if !strings.Contains(emptyHover.Contents.Value, "_0 rows (empty fixture)_") {
		t.Errorf("expected '_0 rows (empty fixture)_' for empty table:\n%s", emptyHover.Contents.Value)
	}

	// 3. Cross-package helper hover: trace line at top + table + truncation
	hLine, hCol := findTokenPos(t, orderTestGo, `testutil.SetupBaseFixtures(t, db)`, `SetupBaseFixtures`)
	helperHover, helperRaw := client.hover(testFile, hLine, hCol+2)
	if helperHover == nil {
		t.Fatalf("expected hover on testutil.SetupBaseFixtures, got nil (raw=%s)", string(helperRaw))
	}
	hmd := strings.TrimSpace(helperHover.Contents.Value)
	firstLine := strings.SplitN(hmd, "\n", 2)[0]
	if !strings.Contains(firstLine, "SetupBaseFixtures") || !strings.Contains(firstLine, "internal/testutil/fixtures.go") {
		t.Errorf("expected helper resolution trace on first line referencing SetupBaseFixtures and internal/testutil/fixtures.go, got:\n%s", hmd)
	}
	if !strings.Contains(hmd, "users") || !strings.Contains(hmd, "... (+2 more rows)") {
		t.Errorf("expected resolved users table and truncation in helper hover:\n%s", hmd)
	}
}

// TestSCEN004_HoverAndInspectValueLookupWithFKRelations verifies SCEN-004 (AC-003, UI-002, REQ-004, REQ-007, REQ-008):
// Value/ID/const reverse lookup with default match_columns=["*"] and FK relation expansion prioritizing
// explicit .fixture-lens.yaml relations before convention (<singular>_id -> <table>.id) relations.
func TestSCEN004_HoverAndInspectValueLookupWithFKRelations(t *testing.T) {
	// Line numbers (1-based):
	// L1:  - id: 101 (Tanaka)
	// L7:  - id: 102 (Sato)
	// L13: - id: 103 (Alice)
	usersYAML := `- id: 101
  name: Tanaka
  email: tanaka@example.com
  role: admin
  created_at: "2026-01-01"

- id: 102
  name: Sato
  email: sato@example.com
  role: member
  created_at: "2026-01-01"

- id: 103
  name: Alice
  email: alice@example.com
  role: member
  created_at: "2026-01-01"
`

	// Line numbers (1-based):
	// L1:  - id: 501 (user_id: 103, author_uid: 101)
	// L8:  - id: 502 (user_id: 103, author_uid: 102, note: Referral | campaign)
	// L15: - id: 503 (user_id: 102, author_uid: 103)
	scoresYAML := `- id: 501
  user_id: 103
  author_uid: 101
  points: 95
  note: Weekly bonus
  created_at: "2026-01-01"

- id: 502
  user_id: 103
  author_uid: 102
  points: 88
  note: "Referral | campaign"
  created_at: "2026-01-01"

- id: 503
  user_id: 102
  author_uid: 103
  points: 72
  note: Reviewed by Alice
  created_at: "2026-01-01"
`

	orderTestGo := `package app

import (
	"database/sql"
	"testing"

	"github.com/go-testfixtures/testfixtures/v3"
)

const targetUserID = 103

func TestOrderWorkflow(t *testing.T) {
	var db *sql.DB
	_, _ = testfixtures.New(
		testfixtures.Database(db),
		testfixtures.Directory("testdata/fixtures"),
	)
	uid := 103
	uname := "Alice"
	fromConst := targetUserID
	_, _, _ = uid, uname, fromConst
}
`

	ws := newTempWorkspace(t, map[string]string{
		"go.mod": "module example.com/scen004\n\ngo 1.24\n",
		".fixture-lens.yaml": `relations:
  - from: "scores.author_uid"
    to: "users.id"
`,
		"testdata/fixtures/users.yaml":  usersYAML,
		"testdata/fixtures/scores.yaml": scoresYAML,
		"order_test.go":                 orderTestGo,
	})

	testFile := filepath.Join(ws, "order_test.go")
	client := startLSPClient(t, ws)
	client.initialize(ws)
	client.didOpen(testFile, orderTestGo)

	// 1. Hover on numeric ID literal `103`
	idLine, idCol := findTokenPos(t, orderTestGo, `uid := 103`, `103`)
	idHover, idRaw := client.hover(testFile, idLine, idCol)
	if idHover == nil {
		t.Fatalf("expected hover on 103, got nil (raw=%s)", string(idRaw))
	}
	md := idHover.Contents.Value
	for _, want := range []string{
		"users",
		"L13",
		"Alice",
		"alice@example.com",
		"[explicit (.fixture-lens.yaml)]",
		"[convention]",
		"scores",
		"501",
		"502",
		"503",
		`Referral \| campaign`,
	} {
		if !strings.Contains(md, want) {
			t.Errorf("hover on 103 missing %q:\n%s", want, md)
		}
	}
	explicitIdx := strings.Index(md, "[explicit (.fixture-lens.yaml)]")
	conventionIdx := strings.Index(md, "[convention]")
	if explicitIdx < 0 || conventionIdx < 0 || explicitIdx >= conventionIdx {
		t.Errorf("expected explicit relation section before convention relation section (explicitIdx=%d, conventionIdx=%d):\n%s", explicitIdx, conventionIdx, md)
	}

	// 2. Hover on non-ID string literal `"Alice"` (default match_columns=["*"])
	nameLine, nameCol := findTokenPos(t, orderTestGo, `uname := "Alice"`, `"Alice"`)
	nameHover, nameRaw := client.hover(testFile, nameLine, nameCol+2)
	if nameHover == nil {
		t.Fatalf("expected hover on \"Alice\" with default match_columns=[\"*\"], got nil (raw=%s)", string(nameRaw))
	}
	if !strings.Contains(nameHover.Contents.Value, "users") || !strings.Contains(nameHover.Contents.Value, "L13") || !strings.Contains(nameHover.Contents.Value, "scores") {
		t.Errorf("expected hover on \"Alice\" to match users L13 and expand related scores:\n%s", nameHover.Contents.Value)
	}

	// 3. Hover on same-scope const `targetUserID` (= 103)
	cLine, cCol := findTokenPos(t, orderTestGo, `fromConst := targetUserID`, `targetUserID`)
	constHover, constRaw := client.hover(testFile, cLine, cCol+2)
	if constHover == nil {
		t.Fatalf("expected hover on const targetUserID (= 103), got nil (raw=%s)", string(constRaw))
	}
	if !strings.Contains(constHover.Contents.Value, "users") || !strings.Contains(constHover.Contents.Value, "Alice") || !strings.Contains(constHover.Contents.Value, "L13") {
		t.Errorf("expected const hover to resolve 103 -> users L13 (Alice):\n%s", constHover.Contents.Value)
	}

	// 4. CLI `fixture-lens inspect` (--line and --col are 1-based) in Markdown and JSON formats
	cliMD, cliErr, err := runCLI(t, ws,
		"inspect",
		"--file", "order_test.go",
		"--line", strconv.Itoa(idLine+1),
		"--col", strconv.Itoa(idCol+1),
		"--format", "markdown",
	)
	if err != nil {
		t.Fatalf("fixture-lens inspect --format markdown failed: %v\nstderr:\n%s\nstdout:\n%s", err, cliErr, cliMD)
	}
	for _, want := range []string{"users", "L13", "Alice", "[explicit (.fixture-lens.yaml)]", "[convention]", "501", "502", "503"} {
		if !strings.Contains(cliMD, want) {
			t.Errorf("CLI inspect markdown missing %q:\n%s", want, cliMD)
		}
	}

	cliJSON, cliJSONErr, err := runCLI(t, ws,
		"inspect",
		"--file", "order_test.go",
		"--line", strconv.Itoa(idLine+1),
		"--col", strconv.Itoa(idCol+1),
		"--format", "json",
	)
	if err != nil {
		t.Fatalf("fixture-lens inspect --format json failed: %v\nstderr:\n%s\nstdout:\n%s", err, cliJSONErr, cliJSON)
	}
	var parsed any
	if err := json.Unmarshal([]byte(cliJSON), &parsed); err != nil {
		t.Fatalf("CLI inspect --format json produced invalid JSON: %v\n%s", err, cliJSON)
	}
	if !jsonContainsString(parsed, "Alice") || !jsonContainsString(parsed, "scores") {
		t.Errorf("CLI inspect JSON missing expected match/related data:\n%s", cliJSON)
	}
}

// TestSCEN005_ScopeIsolationAndMatchColumnsFilter verifies SCEN-005 (AC-003, UI-002, UI-004, REQ-004, REQ-007):
// (A) Fixtures are strictly isolated to the active scope (t.Run ∪ TestXxx ∪ TestMain) with zero cross-test leakage.
// (B) Narrowing match_columns to ["id", "*_id"] keeps ID/FK columns active while returning null for non-matching columns.
func TestSCEN005_ScopeIsolationAndMatchColumnsFilter(t *testing.T) {
	// --- Part A: Test scope isolation ---
	scopeTestGo := `package app

import (
	"database/sql"
	"os"
	"testing"

	"github.com/go-testfixtures/testfixtures/v3"
)

func TestMain(m *testing.M) {
	var db *sql.DB
	_, _ = testfixtures.New(
		testfixtures.Database(db),
		testfixtures.Files("testdata/main/settings.yaml"),
	)
	os.Exit(m.Run())
}

func TestA(t *testing.T) {
	var db *sql.DB
	_, _ = testfixtures.New(
		testfixtures.Database(db),
		testfixtures.Files("testdata/a/users.yaml"),
	)
	outerOrder := "ORD-SUB-A"
	_ = outerOrder

	t.Run("sub", func(t *testing.T) {
		_, _ = testfixtures.New(
			testfixtures.Database(db),
			testfixtures.Files("testdata/a_sub/orders.yaml"),
		)
		subUser := 103
		subGlobal := "global_flag"
		subOrder := "ORD-SUB-A"
		otherTestOnly := 204
		_, _, _, _ = subUser, subGlobal, subOrder, otherTestOnly
	})
}

func TestB(t *testing.T) {
	var db *sql.DB
	_, _ = testfixtures.New(
		testfixtures.Database(db),
		testfixtures.Files("testdata/b/users.yaml"),
	)
	testBUser := 103
	_ = testBUser
}
`

	wsA := newTempWorkspace(t, map[string]string{
		"go.mod": "module example.com/scen005a\n\ngo 1.24\n",
		"testdata/main/settings.yaml": `- id: 9001
  key: global_flag
`,
		"testdata/a/users.yaml": `- id: 103
  name: AliceFromA
`,
		"testdata/a_sub/orders.yaml": `- id: 7001
  code: ORD-SUB-A
`,
		"testdata/b/users.yaml": `- id: 103
  name: BobFromB
- id: 204
  name: OnlyInB
`,
		"scope_test.go": scopeTestGo,
	})

	scopeFile := filepath.Join(wsA, "scope_test.go")
	clientA := startLSPClient(t, wsA)
	clientA.initialize(wsA)
	clientA.didOpen(scopeFile, scopeTestGo)

	// Inside TestA -> t.Run("sub"): 103 sees AliceFromA ONLY (no BobFromB)
	l, c := findTokenPos(t, scopeTestGo, `subUser := 103`, `103`)
	h, raw := clientA.hover(scopeFile, l, c)
	if h == nil {
		t.Fatalf("expected hover on subUser=103 inside TestA/sub, got nil (raw=%s)", string(raw))
	}
	if !strings.Contains(h.Contents.Value, "AliceFromA") {
		t.Errorf("expected AliceFromA in TestA/sub hover:\n%s", h.Contents.Value)
	}
	if strings.Contains(h.Contents.Value, "BobFromB") {
		t.Errorf("cross-test leakage: BobFromB from TestB must NOT appear in TestA/sub:\n%s", h.Contents.Value)
	}

	// Inside TestA -> t.Run("sub"): sees TestMain fixture ("global_flag")
	l, c = findTokenPos(t, scopeTestGo, `subGlobal := "global_flag"`, `"global_flag"`)
	h, raw = clientA.hover(scopeFile, l, c+2)
	if h == nil || !strings.Contains(h.Contents.Value, "settings") {
		t.Errorf("expected TestMain fixture 'settings' visible inside TestA/sub, got hover=%v raw=%s", h, string(raw))
	}

	// Inside TestA -> t.Run("sub"): sees t.Run fixture ("ORD-SUB-A")
	l, c = findTokenPos(t, scopeTestGo, `subOrder := "ORD-SUB-A"`, `"ORD-SUB-A"`)
	h, raw = clientA.hover(scopeFile, l, c+2)
	if h == nil || !strings.Contains(h.Contents.Value, "orders") {
		t.Errorf("expected t.Run fixture 'orders' visible inside TestA/sub, got hover=%v raw=%s", h, string(raw))
	}

	// Inside TestA -> t.Run("sub"): 204 (only in TestB) MUST return null
	l, c = findTokenPos(t, scopeTestGo, `otherTestOnly := 204`, `204`)
	h, raw = clientA.hover(scopeFile, l, c)
	if h != nil {
		t.Errorf("expected null hover for TestB-only ID 204 inside TestA/sub, got:\n%s", string(raw))
	}

	// Inside TestA outer (outside t.Run): "ORD-SUB-A" MUST return null
	l, c = findTokenPos(t, scopeTestGo, `outerOrder := "ORD-SUB-A"`, `"ORD-SUB-A"`)
	h, raw = clientA.hover(scopeFile, l, c+2)
	if h != nil {
		t.Errorf("expected null hover for child t.Run fixture 'ORD-SUB-A' in outer TestA, got:\n%s", string(raw))
	}

	// Inside TestB: 103 sees BobFromB ONLY (no AliceFromA)
	l, c = findTokenPos(t, scopeTestGo, `testBUser := 103`, `103`)
	h, raw = clientA.hover(scopeFile, l, c)
	if h == nil {
		t.Fatalf("expected hover on testBUser=103 inside TestB, got nil (raw=%s)", string(raw))
	}
	if !strings.Contains(h.Contents.Value, "BobFromB") || strings.Contains(h.Contents.Value, "AliceFromA") {
		t.Errorf("expected BobFromB only in TestB hover:\n%s", h.Contents.Value)
	}

	// --- Part B: match_columns narrowed to ["id", "*_id"] ---
	filterTestGo := `package app

import (
	"database/sql"
	"testing"

	"github.com/go-testfixtures/testfixtures/v3"
)

func TestMatchColumnsFilter(t *testing.T) {
	var db *sql.DB
	_, _ = testfixtures.New(
		testfixtures.Database(db),
		testfixtures.Files("testdata/users.yaml"),
	)
	uid := 103
	orgID := 55
	uname := "Alice"
	_, _, _ = uid, orgID, uname
}
`

	wsB := newTempWorkspace(t, map[string]string{
		"go.mod": "module example.com/scen005b\n\ngo 1.24\n",
		".fixture-lens.yaml": `match_columns:
  - "id"
  - "*_id"
`,
		"testdata/users.yaml": `- id: 103
  org_id: 55
  name: Alice
`,
		"filter_test.go": filterTestGo,
	})

	filterFile := filepath.Join(wsB, "filter_test.go")
	clientB := startLSPClient(t, wsB)
	clientB.initialize(wsB)
	clientB.didOpen(filterFile, filterTestGo)

	// `id` column matches
	l, c = findTokenPos(t, filterTestGo, `uid := 103`, `103`)
	if h, raw := clientB.hover(filterFile, l, c); h == nil || !strings.Contains(h.Contents.Value, "Alice") {
		t.Errorf("expected match on id=103 with match_columns=[id, *_id], got raw=%s", string(raw))
	}

	// `*_id` glob column (`org_id`) matches
	l, c = findTokenPos(t, filterTestGo, `orgID := 55`, `55`)
	if h, raw := clientB.hover(filterFile, l, c); h == nil || !strings.Contains(h.Contents.Value, "Alice") {
		t.Errorf("expected match on org_id=55 with match_columns=[id, *_id], got raw=%s", string(raw))
	}

	// `name` column ("Alice") is excluded -> MUST return null
	l, c = findTokenPos(t, filterTestGo, `uname := "Alice"`, `"Alice"`)
	if h, raw := clientB.hover(filterFile, l, c+2); h != nil {
		t.Errorf("expected null hover for \"Alice\" when match_columns=[id, *_id], got:\n%s", string(raw))
	}

	// CLI inspect on "Alice" must also report no match
	inspectOut, _, _ := runCLI(t, wsB,
		"inspect",
		"--file", "filter_test.go",
		"--line", strconv.Itoa(l+1),
		"--col", strconv.Itoa(c+2+1),
		"--format", "markdown",
	)
	if strings.Contains(inspectOut, "### Match:") {
		t.Errorf("expected CLI inspect on excluded column value \"Alice\" to produce no match, got:\n%s", inspectOut)
	}
}
