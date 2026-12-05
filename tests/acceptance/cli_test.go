package acceptance_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// TestSCEN001_ListFixturesStandardAndCustomLoaders verifies SCEN-001 (AC-001, REQ-001, REQ-002, REQ-008):
// Standard testfixtures APIs (Directory, Files, Paths, FilesMultiTables with import alias, const/var/filepath.Join)
// and .fixture-lens.yaml custom_loaders are discovered and accurately reported in both Markdown and JSON formats.
func TestSCEN001_ListFixturesStandardAndCustomLoaders(t *testing.T) {
	ws := newTempWorkspace(t, map[string]string{
		"go.mod": "module example.com/scen001\n\ngo 1.24\n",
		".fixture-lens.yaml": `custom_loaders:
  - name: loadCustomFixtures
    arg_indices: [1]
    multi_table: false
  - name: loadMultiCustom
    arg_indices: [0]
    multi_table: true
`,
		"testdata/dir/users.yaml": `- id: 101
  name: Tanaka
- id: 102
  name: Sato
- id: 103
  name: Alice
`,
		"testdata/dir/orders.yml": `- id: 1001
  user_id: 101
- id: 1002
  user_id: 103
`,
		"testdata/single/scores.yaml": `- id: 501
  user_id: 101
- id: 502
  user_id: 102
- id: 503
  user_id: 103
- id: 504
  user_id: 103
`,
		"testdata/paths/coupons.yaml": `- id: 801
  code: SAVE10
- id: 802
  code: SAVE20
`,
		"testdata/multi/bundle.yaml": `audit_logs:
  - id: 1
    action: create
  - id: 2
    action: update
  - id: 3
    action: delete

tags:
  - id: 10
    label: vip
  - id: 11
    label: beta
`,
		"testdata/custom/products.yaml": `- id: 1
  sku: P-1
- id: 2
  sku: P-2
- id: 3
  sku: P-3
- id: 4
  sku: P-4
- id: 5
  sku: P-5
`,
		"testdata/custom/multi_custom.yaml": `categories:
  - id: 1
    title: Books
  - id: 2
    title: Electronics
`,
		"app_test.go": `package app

import (
	"database/sql"
	"path/filepath"
	"testing"

	tf "github.com/go-testfixtures/testfixtures/v3"
)

const scoresFixturePath = "testdata/single/scores.yaml"

var couponsDir = "testdata/paths"

func loadCustomFixtures(t *testing.T, path string) {}
func loadMultiCustom(path string)                  {}

func TestAllLoaders(t *testing.T) {
	var db *sql.DB
	_, _ = tf.New(
		tf.Database(db),
		tf.Directory("testdata/dir"),
		tf.Files(scoresFixturePath),
		tf.Paths(filepath.Join(couponsDir, "coupons.yaml")),
		tf.FilesMultiTables("testdata/multi/bundle.yaml"),
	)
	loadCustomFixtures(t, "testdata/custom/products.yaml")
	loadMultiCustom("testdata/custom/multi_custom.yaml")
}
`,
	})

	type expectedTable struct {
		name string
		path string
		rows int
	}
	expected := []expectedTable{
		{name: "users", path: "testdata/dir/users.yaml", rows: 3},
		{name: "orders", path: "testdata/dir/orders.yml", rows: 2},
		{name: "scores", path: "testdata/single/scores.yaml", rows: 4},
		{name: "coupons", path: "testdata/paths/coupons.yaml", rows: 2},
		{name: "audit_logs", path: "testdata/multi/bundle.yaml", rows: 3},
		{name: "tags", path: "testdata/multi/bundle.yaml", rows: 2},
		{name: "products", path: "testdata/custom/products.yaml", rows: 5},
		{name: "categories", path: "testdata/custom/multi_custom.yaml", rows: 2},
	}

	// 1. Markdown format
	mdOut, mdErr, err := runCLI(t, ws, "list-fixtures", "--file", "app_test.go", "--format", "markdown")
	if err != nil {
		t.Fatalf("list-fixtures --format markdown failed: %v\nstderr:\n%s\nstdout:\n%s", err, mdErr, mdOut)
	}
	for _, exp := range expected {
		if !strings.Contains(mdOut, exp.name) {
			t.Errorf("markdown output missing table %q:\n%s", exp.name, mdOut)
		}
		if !strings.Contains(mdOut, exp.path) {
			t.Errorf("markdown output missing path %q:\n%s", exp.path, mdOut)
		}
		// Verify exact row count appears on a line referencing the table.
		foundRowCount := false
		countStr := fmt.Sprintf("%d", exp.rows)
		for _, line := range strings.Split(mdOut, "\n") {
			if strings.Contains(line, exp.name) && strings.Contains(line, countStr) {
				foundRowCount = true
				break
			}
		}
		if !foundRowCount {
			t.Errorf("markdown output missing row count %d on line for table %q:\n%s", exp.rows, exp.name, mdOut)
		}
	}

	// 2. JSON format
	jsonOut, jsonErr, err := runCLI(t, ws, "list-fixtures", "--file", "app_test.go", "--format", "json")
	if err != nil {
		t.Fatalf("list-fixtures --format json failed: %v\nstderr:\n%s\nstdout:\n%s", err, jsonErr, jsonOut)
	}
	var parsed any
	if err := json.Unmarshal([]byte(jsonOut), &parsed); err != nil {
		t.Fatalf("list-fixtures --format json produced invalid JSON: %v\noutput:\n%s", err, jsonOut)
	}
	for _, exp := range expected {
		if !jsonContainsTableEntry(parsed, exp.name, exp.path, exp.rows) {
			t.Errorf("JSON output missing structured entry for table=%q path=%q rows=%d:\n%s", exp.name, exp.path, exp.rows, jsonOut)
		}
	}
}

// TestSCEN002_ListFixturesCrossPackageHelpersAndDepth verifies SCEN-002 (AC-001, REQ-001, REQ-002, REQ-008):
// Cross-package helpers inside the same Go module (including hardcoded no-path-arg helpers and multi-hop helpers)
// are traced up to max_helper_depth, while stdlib/external packages are ignored and deeper chains stop cleanly.
func TestSCEN002_ListFixturesCrossPackageHelpersAndDepth(t *testing.T) {
	ws := newTempWorkspace(t, map[string]string{
		"go.mod": "module example.com/scen002\n\ngo 1.24\n",
		".fixture-lens.yaml": `max_helper_depth: 2
`,
		"service/testdata/base/users.yaml": `- id: 101
  name: Tanaka
- id: 102
  name: Sato
- id: 103
  name: Alice
`,
		"service/testdata/base/roles.yaml": `- id: 1
  name: admin
- id: 2
  name: member
`,
		"testdata/deep/orders.yaml": `- id: 201
  total: 100
- id: 202
  total: 200
- id: 203
  total: 300
- id: 204
  total: 400
`,
		"testdata/toodeep/hidden_table.yaml": `- id: 901
  note: should not be resolved past max_helper_depth
- id: 902
  note: beyond depth 2
`,
		"internal/testutil/fixtures.go": `package testutil

import (
	"database/sql"
	"testing"

	"example.com/scen002/internal/subhelper"
	"github.com/go-testfixtures/testfixtures/v3"
)

func SetupBaseFixtures(t *testing.T, db *sql.DB) {
	t.Helper()
	_, _ = testfixtures.New(
		testfixtures.Database(db),
		testfixtures.Directory("testdata/base"),
	)
}

func SetupChainDepth2(t *testing.T, db *sql.DB) {
	t.Helper()
	subhelper.LoadLevel2(t, db)
}

func SetupTooDeep(t *testing.T, db *sql.DB) {
	t.Helper()
	subhelper.LoadLevel2To3(t, db)
}
`,
		"internal/subhelper/sub.go": `package subhelper

import (
	"database/sql"
	"testing"

	"github.com/go-testfixtures/testfixtures/v3"
)

func LoadLevel2(t *testing.T, db *sql.DB) {
	t.Helper()
	_, _ = testfixtures.New(
		testfixtures.Database(db),
		testfixtures.Files("testdata/deep/orders.yaml"),
	)
}

func LoadLevel2To3(t *testing.T, db *sql.DB) {
	t.Helper()
	LoadLevel3(t, db)
}

func LoadLevel3(t *testing.T, db *sql.DB) {
	t.Helper()
	_, _ = testfixtures.New(
		testfixtures.Database(db),
		testfixtures.Files("testdata/toodeep/hidden_table.yaml"),
	)
}
`,
		"service/order_test.go": `package service

import (
	"database/sql"
	"fmt"
	"testing"

	"example.com/scen002/internal/testutil"
)

func TestCrossPackageHelpers(t *testing.T) {
	var db *sql.DB
	fmt.Println("stdlib call should not be followed")
	testutil.SetupBaseFixtures(t, db)
	testutil.SetupChainDepth2(t, db)
	testutil.SetupTooDeep(t, db)
}
`,
	})

	jsonOut, jsonErr, err := runCLI(t, ws, "list-fixtures", "--file", "service/order_test.go", "--format", "json")
	if err != nil {
		t.Fatalf("list-fixtures failed: %v\nstderr:\n%s\nstdout:\n%s", err, jsonErr, jsonOut)
	}
	var parsed any
	if err := json.Unmarshal([]byte(jsonOut), &parsed); err != nil {
		t.Fatalf("invalid JSON from list-fixtures: %v\n%s", err, jsonOut)
	}

	if !jsonContainsTableEntry(parsed, "users", "testdata/base/users.yaml", 3) {
		t.Errorf("expected users (3 rows) from depth-1 helper SetupBaseFixtures:\n%s", jsonOut)
	}
	if !jsonContainsTableEntry(parsed, "roles", "testdata/base/roles.yaml", 2) {
		t.Errorf("expected roles (2 rows) from depth-1 helper SetupBaseFixtures:\n%s", jsonOut)
	}
	if !jsonContainsTableEntry(parsed, "orders", "testdata/deep/orders.yaml", 4) {
		t.Errorf("expected orders (4 rows) from depth-2 helper SetupChainDepth2 -> LoadLevel2:\n%s", jsonOut)
	}
	if jsonContainsString(parsed, "hidden_table") {
		t.Errorf("expected depth-3 helper table hidden_table to be excluded by max_helper_depth=2:\n%s", jsonOut)
	}
}
