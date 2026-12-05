package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCLIFlagValidation(t *testing.T) {
	if err := runListFixtures(nil); err == nil {
		t.Errorf("expected error when --file is omitted for list-fixtures")
	}
	if err := runInspect([]string{"--file", "a.go", "--line", "0", "--col", "1"}); err == nil {
		t.Errorf("expected error when --line <= 0 for inspect")
	}
	if err := runListFixtures([]string{"--file", "missing_test.go", "--format", "xml"}); err == nil {
		t.Errorf("expected error for invalid format or missing file")
	}

	ws := t.TempDir()
	testFile := filepath.Join(ws, "sample_test.go")
	if err := os.WriteFile(testFile, []byte("package app\nfunc TestEmpty() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runListFixtures([]string{"--file", testFile, "--format", "invalid"}); err == nil {
		t.Errorf("expected error for unsupported format")
	}
}
