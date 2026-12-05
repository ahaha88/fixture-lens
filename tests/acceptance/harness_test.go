package acceptance_test

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	binTempDir string

	cliBuildOnce sync.Once
	cliBinPath   string
	cliBuildErr  error

	lspBuildOnce sync.Once
	lspBinPath   string
	lspBuildErr  error
)

func TestMain(m *testing.M) {
	var err error
	binTempDir, err = os.MkdirTemp("", "fixture-lens-acceptance-bins-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to create temp bin dir: %v\n", err)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(binTempDir)
	os.Exit(code)
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed to locate test file path via runtime.Caller")
	}
	// tests/acceptance/harness_test.go -> repo root is 2 levels up from tests/acceptance
	root := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("go.mod not found at inferred repo root %s: %v", root, err)
	}
	return root
}

func goBuildEnv() []string {
	env := os.Environ()
	hasGoCache := false
	for _, kv := range env {
		if strings.HasPrefix(kv, "GOCACHE=") && len(kv) > len("GOCACHE=") {
			hasGoCache = true
			break
		}
	}
	if !hasGoCache {
		env = append(env, "GOCACHE=/tmp/go-build")
	}
	return env
}

func buildCLIBinary(t *testing.T) string {
	t.Helper()
	cliBuildOnce.Do(func() {
		root := repoRoot(t)
		outPath := filepath.Join(binTempDir, "fixture-lens")
		cmd := exec.Command("go", "build", "-o", outPath, "./cmd/fixture-lens")
		cmd.Dir = root
		cmd.Env = goBuildEnv()
		out, err := cmd.CombinedOutput()
		if err != nil {
			cliBuildErr = fmt.Errorf("go build ./cmd/fixture-lens failed: %v\n%s", err, strings.TrimSpace(string(out)))
			return
		}
		cliBinPath = outPath
	})
	if cliBuildErr != nil {
		t.Fatalf("CLI binary unavailable: %v", cliBuildErr)
	}
	return cliBinPath
}

func buildLSPBinary(t *testing.T) string {
	t.Helper()
	lspBuildOnce.Do(func() {
		root := repoRoot(t)
		outPath := filepath.Join(binTempDir, "fixture-lens-lsp")
		cmd := exec.Command("go", "build", "-o", outPath, "./cmd/fixture-lens-lsp")
		cmd.Dir = root
		cmd.Env = goBuildEnv()
		out, err := cmd.CombinedOutput()
		if err != nil {
			lspBuildErr = fmt.Errorf("go build ./cmd/fixture-lens-lsp failed: %v\n%s", err, strings.TrimSpace(string(out)))
			return
		}
		lspBinPath = outPath
	})
	if lspBuildErr != nil {
		t.Fatalf("LSP binary unavailable: %v", lspBuildErr)
	}
	return lspBinPath
}

func runCLI(t *testing.T, workDir string, args ...string) (string, string, error) {
	t.Helper()
	bin := buildCLIBinary(t)
	cmd := exec.Command(bin, args...)
	cmd.Dir = workDir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func newTempWorkspace(t *testing.T, files map[string]string) string {
	t.Helper()
	rawDir := t.TempDir()
	// Resolve macOS /var -> /private/var symlink so file:// URIs match LSP responses consistently.
	dir, err := filepath.EvalSymlinks(rawDir)
	if err != nil {
		dir = rawDir
	}
	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(full), err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}
	return dir
}

func fileURI(path string) string {
	abs, err := filepath.Abs(path)
	if err == nil {
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			abs = resolved
		}
	} else {
		abs = path
	}
	u := url.URL{
		Scheme: "file",
		Path:   filepath.ToSlash(abs),
	}
	return u.String()
}

func uriToPath(t *testing.T, rawURI string) string {
	t.Helper()
	u, err := url.Parse(rawURI)
	if err != nil {
		t.Fatalf("invalid URI %q: %v", rawURI, err)
	}
	if u.Scheme != "file" {
		t.Fatalf("expected file:// URI, got %q", rawURI)
	}
	p := filepath.FromSlash(u.Path)
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return resolved
	}
	return filepath.Clean(p)
}

// findTokenPos returns 0-based (line, col) of the first occurrence of needle inside the first line containing lineSubstr.
// If lineSubstr is empty, searches the entire content.
func findTokenPos(t *testing.T, content, lineSubstr, needle string) (int, int) {
	t.Helper()
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		if lineSubstr != "" && !strings.Contains(line, lineSubstr) {
			continue
		}
		if idx := strings.Index(line, needle); idx >= 0 {
			return i, idx
		}
	}
	t.Fatalf("token %q (line filter %q) not found in content", needle, lineSubstr)
	return -1, -1
}

// sha256File returns hex-encoded SHA-256 digest of a file.
func sha256File(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read file for sha256 %s: %v", path, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// jsonContainsTableEntry recursively checks that a parsed JSON value contains an object
// describing the expected table name, file path suffix/substring, and exact integer row count.
func jsonContainsTableEntry(v any, tableName, pathSubstr string, expectedRows int) bool {
	switch node := v.(type) {
	case map[string]any:
		hasTable := false
		hasPath := false
		hasCount := false
		for _, val := range node {
			switch tv := val.(type) {
			case string:
				if tv == tableName {
					hasTable = true
				}
				if strings.Contains(filepath.ToSlash(tv), filepath.ToSlash(pathSubstr)) {
					hasPath = true
				}
			case float64:
				if int(tv) == expectedRows && tv == float64(expectedRows) {
					hasCount = true
				}
			case []any:
				if len(tv) == expectedRows {
					hasCount = true
				}
			}
		}
		if hasTable && hasPath && hasCount {
			return true
		}
		for _, val := range node {
			if jsonContainsTableEntry(val, tableName, pathSubstr, expectedRows) {
				return true
			}
		}
	case []any:
		for _, elem := range node {
			if jsonContainsTableEntry(elem, tableName, pathSubstr, expectedRows) {
				return true
			}
		}
	}
	return false
}

// jsonContainsString recursively checks whether any string value in parsed JSON contains substr.
func jsonContainsString(v any, substr string) bool {
	switch node := v.(type) {
	case string:
		return strings.Contains(node, substr)
	case map[string]any:
		for _, val := range node {
			if jsonContainsString(val, substr) {
				return true
			}
		}
	case []any:
		for _, elem := range node {
			if jsonContainsString(elem, substr) {
				return true
			}
		}
	}
	return false
}

// --- Markdown Table Helpers ---

type mdTable struct {
	Headers []string
	Rows    [][]string
}

// parseMarkdownTables extracts all GFM tables from a markdown document.
func parseMarkdownTables(md string) []mdTable {
	lines := strings.Split(md, "\n")
	var tables []mdTable
	for i := 0; i+1 < len(lines); i++ {
		hdr := strings.TrimSpace(lines[i])
		sep := strings.TrimSpace(lines[i+1])
		if !strings.HasPrefix(hdr, "|") || !strings.HasPrefix(sep, "|") {
			continue
		}
		if !isGFMSeparatorLine(sep) {
			continue
		}
		tbl := mdTable{Headers: splitGFMRow(hdr)}
		j := i + 2
		for j < len(lines) {
			row := strings.TrimSpace(lines[j])
			if !strings.HasPrefix(row, "|") {
				break
			}
			tbl.Rows = append(tbl.Rows, splitGFMRow(row))
			j++
		}
		tables = append(tables, tbl)
		i = j - 1
	}
	return tables
}

func isGFMSeparatorLine(line string) bool {
	cells := splitGFMRow(line)
	if len(cells) == 0 {
		return false
	}
	for _, c := range cells {
		c = strings.TrimSpace(c)
		if len(c) < 3 {
			return false
		}
		trimmed := strings.Trim(c, ":-")
		if trimmed != "" || !strings.Contains(c, "---") {
			return false
		}
	}
	return true
}

// splitGFMRow splits a Markdown table row on unescaped '|' delimiters.
func splitGFMRow(line string) []string {
	s := strings.TrimSpace(line)
	s = strings.TrimPrefix(s, "|")
	s = strings.TrimSuffix(s, "|")
	var cells []string
	var cur strings.Builder
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			cur.WriteByte('\\')
			cur.WriteByte(ch)
			escaped = false
			continue
		}
		if ch == '\\' {
			escaped = true
			continue
		}
		if ch == '|' {
			cells = append(cells, strings.TrimSpace(cur.String()))
			cur.Reset()
			continue
		}
		cur.WriteByte(ch)
	}
	if escaped {
		cur.WriteByte('\\')
	}
	cells = append(cells, strings.TrimSpace(cur.String()))
	return cells
}

// --- LSP JSON-RPC Client ---

type lspPosition struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type lspRange struct {
	Start lspPosition `json:"start"`
	End   lspPosition `json:"end"`
}

type lspLocation struct {
	URI   string   `json:"uri"`
	Range lspRange `json:"range"`
}

type lspMarkupContent struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

type lspHover struct {
	Contents lspMarkupContent `json:"contents"`
	Range    *lspRange        `json:"range,omitempty"`
}

type lspInlayHint struct {
	Position     lspPosition     `json:"position"`
	Label        json.RawMessage `json:"label"`
	PaddingLeft  *bool           `json:"paddingLeft,omitempty"`
	PaddingRight *bool           `json:"paddingRight,omitempty"`
}

func (h lspInlayHint) LabelText(t *testing.T) string {
	t.Helper()
	var s string
	if err := json.Unmarshal(h.Label, &s); err == nil {
		return s
	}
	var parts []struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(h.Label, &parts); err == nil {
		var b strings.Builder
		for _, p := range parts {
			b.WriteString(p.Value)
		}
		return b.String()
	}
	t.Fatalf("unexpected inlayHint label JSON: %s", string(h.Label))
	return ""
}

type lspNotification struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type lspResponse struct {
	ID     *int            `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type lspClient struct {
	t      *testing.T
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stderr bytes.Buffer

	writeMu sync.Mutex
	nextID  int

	pendMu  sync.Mutex
	pending map[int]chan lspResponse

	notifMu       sync.Mutex
	notifications []lspNotification

	doneCh chan struct{}
	closed bool
}

func startLSPClient(t *testing.T, workDir string) *lspClient {
	t.Helper()
	bin := buildLSPBinary(t)
	cmd := exec.Command(bin)
	cmd.Dir = workDir
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("lsp stdin pipe: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("lsp stdout pipe: %v", err)
	}
	c := &lspClient{
		t:       t,
		cmd:     cmd,
		stdin:   stdin,
		pending: make(map[int]chan lspResponse),
		doneCh:  make(chan struct{}),
	}
	cmd.Stderr = &c.stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start fixture-lens-lsp: %v", err)
	}

	go c.readLoop(bufio.NewReader(stdout))

	t.Cleanup(func() {
		if !c.closed {
			c.shutdownAndClose()
		}
	})
	return c
}

func (c *lspClient) readLoop(r *bufio.Reader) {
	defer close(c.doneCh)
	for {
		contentLen := -1
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				break
			}
			colon := strings.IndexByte(line, ':')
			if colon <= 0 {
				continue
			}
			name := strings.ToLower(strings.TrimSpace(line[:colon]))
			val := strings.TrimSpace(line[colon+1:])
			if name == "content-length" {
				n, err := strconv.Atoi(val)
				if err == nil {
					contentLen = n
				}
			}
		}
		if contentLen < 0 {
			continue
		}
		payload := make([]byte, contentLen)
		if _, err := io.ReadFull(r, payload); err != nil {
			return
		}
		var msg lspResponse
		if err := json.Unmarshal(payload, &msg); err != nil {
			continue
		}
		if msg.ID != nil && msg.Method == "" {
			c.pendMu.Lock()
			ch, ok := c.pending[*msg.ID]
			if ok {
				delete(c.pending, *msg.ID)
			}
			c.pendMu.Unlock()
			if ok {
				ch <- msg
			}
			continue
		}
		if msg.Method != "" && msg.ID == nil {
			c.notifMu.Lock()
			c.notifications = append(c.notifications, lspNotification{
				Method: msg.Method,
				Params: msg.Params,
			})
			c.notifMu.Unlock()
			continue
		}
		// Server-to-client request: respond with null so server never blocks.
		if msg.Method != "" && msg.ID != nil {
			_ = c.writeMessage(map[string]any{
				"jsonrpc": "2.0",
				"id":      *msg.ID,
				"result":  nil,
			})
		}
	}
}

func (c *lspClient) writeMessage(msg any) error {
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	frame := fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body)
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err = io.WriteString(c.stdin, frame)
	return err
}

func (c *lspClient) request(method string, params any) json.RawMessage {
	c.t.Helper()
	c.pendMu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan lspResponse, 1)
	c.pending[id] = ch
	c.pendMu.Unlock()

	err := c.writeMessage(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	})
	if err != nil {
		c.t.Fatalf("lsp send %s: %v (stderr=%s)", method, err, c.stderr.String())
	}

	select {
	case resp := <-ch:
		if resp.Error != nil {
			c.t.Fatalf("lsp %s returned error (%d): %s (stderr=%s)", method, resp.Error.Code, resp.Error.Message, c.stderr.String())
		}
		return resp.Result
	case <-c.doneCh:
		c.t.Fatalf("lsp process exited prematurely while waiting for %s (stderr=%s)", method, c.stderr.String())
	case <-time.After(10 * time.Second):
		c.t.Fatalf("lsp %s timed out after 10s (stderr=%s)", method, c.stderr.String())
	}
	return nil
}

func (c *lspClient) notify(method string, params any) {
	c.t.Helper()
	if err := c.writeMessage(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	}); err != nil {
		c.t.Fatalf("lsp notify %s: %v", method, err)
	}
}

func (c *lspClient) initialize(workDir string) map[string]any {
	c.t.Helper()
	raw := c.request("initialize", map[string]any{
		"processId": os.Getpid(),
		"rootUri":   fileURI(workDir),
		"rootPath":  workDir,
		"capabilities": map[string]any{
			"textDocument": map[string]any{
				"hover": map[string]any{
					"contentFormat": []string{"markdown", "plaintext"},
				},
			},
		},
	})
	var res map[string]any
	if err := json.Unmarshal(raw, &res); err != nil {
		c.t.Fatalf("unmarshal initialize result: %v (raw=%s)", err, string(raw))
	}
	c.notify("initialized", map[string]any{})
	return res
}

func (c *lspClient) didOpen(filePath, text string) {
	c.t.Helper()
	c.notify("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{
			"uri":        fileURI(filePath),
			"languageId": "go",
			"version":    1,
			"text":       text,
		},
	})
}

func (c *lspClient) hover(filePath string, line, character int) (*lspHover, json.RawMessage) {
	c.t.Helper()
	raw := c.request("textDocument/hover", map[string]any{
		"textDocument": map[string]any{"uri": fileURI(filePath)},
		"position":     map[string]any{"line": line, "character": character},
	})
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, raw
	}
	var h lspHover
	if err := json.Unmarshal(trimmed, &h); err != nil {
		c.t.Fatalf("unmarshal hover result: %v (raw=%s)", err, string(raw))
	}
	return &h, raw
}

func (c *lspClient) inlayHint(filePath string, startLine, endLine int) []lspInlayHint {
	c.t.Helper()
	raw := c.request("textDocument/inlayHint", map[string]any{
		"textDocument": map[string]any{"uri": fileURI(filePath)},
		"range": map[string]any{
			"start": map[string]any{"line": startLine, "character": 0},
			"end":   map[string]any{"line": endLine, "character": 0},
		},
	})
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil
	}
	var hints []lspInlayHint
	if err := json.Unmarshal(trimmed, &hints); err != nil {
		c.t.Fatalf("unmarshal inlayHint result: %v (raw=%s)", err, string(raw))
	}
	return hints
}

func (c *lspClient) definition(filePath string, line, character int) ([]lspLocation, bool) {
	c.t.Helper()
	raw := c.request("textDocument/definition", map[string]any{
		"textDocument": map[string]any{"uri": fileURI(filePath)},
		"position":     map[string]any{"line": line, "character": character},
	})
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, true
	}
	if trimmed[0] == '[' {
		var locs []lspLocation
		if err := json.Unmarshal(trimmed, &locs); err != nil {
			c.t.Fatalf("unmarshal []Location: %v (raw=%s)", err, string(raw))
		}
		return locs, false
	}
	var loc lspLocation
	if err := json.Unmarshal(trimmed, &loc); err != nil {
		c.t.Fatalf("unmarshal Location: %v (raw=%s)", err, string(raw))
	}
	return []lspLocation{loc}, false
}

func (c *lspClient) getNotifications() []lspNotification {
	c.notifMu.Lock()
	defer c.notifMu.Unlock()
	cp := make([]lspNotification, len(c.notifications))
	copy(cp, c.notifications)
	return cp
}

func (c *lspClient) shutdownAndClose() {
	if c.closed {
		return
	}
	c.closed = true
	_ = c.writeMessage(map[string]any{
		"jsonrpc": "2.0",
		"id":      999999,
		"method":  "shutdown",
		"params":  nil,
	})
	_ = c.writeMessage(map[string]any{
		"jsonrpc": "2.0",
		"method":  "exit",
		"params":  nil,
	})
	_ = c.stdin.Close()

	waitDone := make(chan error, 1)
	go func() { waitDone <- c.cmd.Wait() }()
	select {
	case <-waitDone:
	case <-time.After(3 * time.Second):
		_ = c.cmd.Process.Kill()
		<-waitDone
	}
}
