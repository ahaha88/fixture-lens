package lsp_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/fixture-lens/fixture-lens/internal/lsp"
)

func writeLSPFrame(t *testing.T, w io.Writer, msg any) {
	t.Helper()
	b, err := json.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(w, "Content-Length: %d\r\n\r\n%s", len(b), b); err != nil {
		t.Fatal(err)
	}
}

func readLSPFrame(t *testing.T, r *bufio.Reader) map[string]any {
	t.Helper()
	contentLen := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("readLSPFrame header: %v", err)
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		if strings.HasPrefix(strings.ToLower(line), "content-length:") {
			n, _ := strconv.Atoi(strings.TrimSpace(strings.SplitN(line, ":", 2)[1]))
			contentLen = n
		}
	}
	buf := make([]byte, contentLen)
	if _, err := io.ReadFull(r, buf); err != nil {
		t.Fatalf("readLSPFrame body: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(buf, &out); err != nil {
		t.Fatalf("unmarshal LSP frame: %v", err)
	}
	return out
}

func TestLSPServerInitializeHoverAndShutdown(t *testing.T) {
	ws := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ws, "testdata"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module example.com/lsptest\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "testdata", "users.yaml"), []byte("- id: 101\n  name: Tanaka\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testGo := `package app

import (
	"database/sql"
	"testing"
	"github.com/go-testfixtures/testfixtures/v3"
)

func TestLSP(t *testing.T) {
	var db *sql.DB
	_, _ = testfixtures.New(testfixtures.Database(db), testfixtures.Files("testdata/users.yaml"))
	id := 101
	_ = id
}
`
	testPath := filepath.Join(ws, "lsp_test.go")
	if err := os.WriteFile(testPath, []byte(testGo), 0o644); err != nil {
		t.Fatal(err)
	}

	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()

	srv := lsp.NewServer(c2sR, s2cW)
	done := make(chan error, 1)
	go func() {
		done <- srv.Run()
	}()

	reader := bufio.NewReader(s2cR)

	// Initialize
	writeLSPFrame(t, c2sW, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"rootUri": "file://" + filepath.ToSlash(ws),
		},
	})
	initResp := readLSPFrame(t, reader)
	res := initResp["result"].(map[string]any)
	caps := res["capabilities"].(map[string]any)
	if _, has := caps["completionProvider"]; has {
		t.Errorf("must not advertise completionProvider")
	}
	if _, has := caps["diagnosticProvider"]; has {
		t.Errorf("must not advertise diagnosticProvider")
	}

	// Open + Hover on 101
	writeLSPFrame(t, c2sW, map[string]any{
		"jsonrpc": "2.0",
		"method":  "textDocument/didOpen",
		"params": map[string]any{
			"textDocument": map[string]any{
				"uri":        "file://" + filepath.ToSlash(testPath),
				"languageId": "go",
				"version":    1,
				"text":       testGo,
			},
		},
	})
	writeLSPFrame(t, c2sW, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "textDocument/hover",
		"params": map[string]any{
			"textDocument": map[string]any{"uri": "file://" + filepath.ToSlash(testPath)},
			"position":     map[string]any{"line": 11, "character": 7},
		},
	})
	hoverResp := readLSPFrame(t, reader)
	hoverRes, ok := hoverResp["result"].(map[string]any)
	if !ok || hoverRes == nil {
		t.Fatalf("expected hover result, got %+v", hoverResp)
	}
	contents := hoverRes["contents"].(map[string]any)
	if !strings.Contains(contents["value"].(string), "Tanaka") {
		t.Errorf("expected Tanaka in hover markdown: %v", contents["value"])
	}

	// Shutdown & exit
	writeLSPFrame(t, c2sW, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "shutdown", "params": nil})
	_ = readLSPFrame(t, reader)
	writeLSPFrame(t, c2sW, map[string]any{"jsonrpc": "2.0", "method": "exit", "params": nil})
	_ = c2sW.Close()

	if err := <-done; err != nil {
		t.Fatalf("server exited with error: %v", err)
	}
}

func TestLSPServerRejectsMalformedAndOversizedFrames(t *testing.T) {
	cases := []struct {
		name  string
		input string
	}{
		{
			name:  "non_numeric_content_length",
			input: "Content-Length: notanumber\r\n\r\n{}",
		},
		{
			name:  "negative_content_length",
			input: "Content-Length: -10\r\n\r\n{}",
		},
		{
			name:  "oversized_content_length",
			input: "Content-Length: 999999999\r\n\r\n{}",
		},
		{
			name:  "missing_content_length",
			input: "Content-Type: application/vscode-jsonrpc; charset=utf-8\r\n\r\n{}",
		},
		{
			name:  "oversized_header_line",
			input: "X-Pad: " + strings.Repeat("a", 9000) + "\r\nContent-Length: 2\r\n\r\n{}",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			srv := lsp.NewServer(strings.NewReader(tc.input), &out)
			err := srv.Run()
			if err == nil {
				t.Fatalf("expected framing error for %s, got nil", tc.name)
			}
		})
	}
}
