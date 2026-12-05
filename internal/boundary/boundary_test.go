package boundary_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/fixture-lens/fixture-lens/internal/boundary"
)

func TestBoundaryAllowsInWorkspaceAndBlocksEscape(t *testing.T) {
	parentRaw := t.TempDir()
	parent, err := filepath.EvalSymlinks(parentRaw)
	if err != nil {
		parent = parentRaw
	}
	outsideFile := filepath.Join(parent, "outside.yaml")
	if err := os.WriteFile(outsideFile, []byte("- id: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ws := filepath.Join(parent, "ws")
	subDir := filepath.Join(ws, "pkg", "sub")
	tdDir := filepath.Join(ws, "testdata")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(tdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	insideFile := filepath.Join(tdDir, "users.yaml")
	if err := os.WriteFile(insideFile, []byte("- id: 101\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Symlink inside workspace pointing outside workspace.
	escapeLink := filepath.Join(tdDir, "escape.yaml")
	if err := os.Symlink(outsideFile, escapeLink); err != nil {
		t.Fatal(err)
	}

	guard := boundary.New(ws, ws)

	// Valid relative path staying inside workspace
	got, allowed, found := guard.Resolve("../../testdata/users.yaml", []string{subDir, ws})
	if !allowed || !found || got != insideFile {
		t.Errorf("expected in-workspace relative path allowed+found, got (%q, allowed=%v, found=%v)", got, allowed, found)
	}

	// Deeper helper search base: root-level caller (ws) calling helper in internal/testutil with ../../testdata/users.yaml
	helperDir := filepath.Join(ws, "internal", "testutil")
	if err := os.MkdirAll(helperDir, 0o755); err != nil {
		t.Fatal(err)
	}
	got, allowed, found = guard.Resolve("../../testdata/users.yaml", []string{ws, helperDir, ws})
	if !allowed || !found || got != insideFile {
		t.Errorf("expected deeper helper relative path allowed+found, got (%q, allowed=%v, found=%v)", got, allowed, found)
	}

	// Deeper helper traversal escaping workspace must still be blocked
	_, allowed, _ = guard.Resolve("../../../outside.yaml", []string{ws, helperDir, ws})
	if allowed {
		t.Errorf("expected ../../../outside.yaml from deeper helper to be blocked")
	}

	// Out-of-boundary search base must be ignored
	_, allowed, _ = guard.Resolve("outside.yaml", []string{parent})
	if allowed {
		t.Errorf("expected out-of-boundary searchBase to be rejected")
	}

	// Traversal outside workspace must be blocked immediately
	_, allowed, _ = guard.Resolve("../outside.yaml", []string{ws})
	if allowed {
		t.Errorf("expected ../outside.yaml to be blocked")
	}

	// Deep traversal to /etc/passwd must be blocked
	_, allowed, _ = guard.Resolve("../../etc/passwd", []string{ws})
	if allowed {
		t.Errorf("expected ../../etc/passwd to be blocked")
	}

	// Symlink escaping workspace must be blocked
	_, allowed, _ = guard.Resolve("testdata/escape.yaml", []string{ws})
	if allowed {
		t.Errorf("expected symlink escaping workspace to be blocked")
	}

	// Absolute path outside workspace must be blocked
	_, allowed, _ = guard.Resolve(outsideFile, []string{ws})
	if allowed {
		t.Errorf("expected absolute path outside workspace to be blocked")
	}
}
