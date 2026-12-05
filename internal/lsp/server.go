package lsp

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/fixture-lens/fixture-lens/internal/analyzer"
	"github.com/fixture-lens/fixture-lens/internal/engine"
)

type Server struct {
	reader  *bufio.Reader
	writer  io.Writer
	writeMu sync.Mutex

	eng          *engine.Engine
	shuttingDown bool
}

func NewServer(r io.Reader, w io.Writer) *Server {
	return &Server{
		reader: bufio.NewReader(r),
		writer: w,
		eng:    engine.New(""),
	}
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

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
	Position     lspPosition `json:"position"`
	Label        string      `json:"label"`
	PaddingLeft  bool        `json:"paddingLeft"`
	PaddingRight bool        `json:"paddingRight"`
}

// Run processes JSON-RPC 2.0 LSP messages until EOF or exit notification.
func (s *Server) Run() error {
	for {
		payload, err := s.readFrame()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}

		var msg rpcMessage
		if err := json.Unmarshal(payload, &msg); err != nil {
			continue
		}

		if msg.Method == "exit" {
			return nil
		}

		s.handleMessageSafe(msg)
	}
}

func (s *Server) handleMessageSafe(msg rpcMessage) {
	defer func() {
		if r := recover(); r != nil {
			s.logMessage(2, fmt.Sprintf("fixture-lens-lsp recovered from panic on %s: %v", msg.Method, r))
			if len(msg.ID) > 0 {
				_ = s.sendResult(msg.ID, nil)
			}
		}
	}()

	isRequest := len(msg.ID) > 0

	switch msg.Method {
	case "initialize":
		s.handleInitialize(msg)
	case "initialized", "$/cancelRequest", "$/setTrace":
		// Notifications: no response needed.
	case "shutdown":
		s.shuttingDown = true
		if isRequest {
			_ = s.sendResult(msg.ID, nil)
		}
	case "textDocument/didOpen":
		s.handleDidOpen(msg.Params)
	case "textDocument/didChange":
		s.handleDidChange(msg.Params)
	case "textDocument/didClose":
		s.handleDidClose(msg.Params)
	case "textDocument/hover":
		s.handleHover(msg)
	case "textDocument/inlayHint":
		s.handleInlayHint(msg)
	case "textDocument/definition":
		s.handleDefinition(msg)
	default:
		if isRequest {
			_ = s.sendError(msg.ID, -32601, "method not found: "+msg.Method)
		}
	}
}

func (s *Server) handleInitialize(msg rpcMessage) {
	var params struct {
		RootURI          string `json:"rootUri"`
		RootPath         string `json:"rootPath"`
		WorkspaceFolders []struct {
			URI string `json:"uri"`
		} `json:"workspaceFolders"`
	}
	_ = json.Unmarshal(msg.Params, &params)

	root := ""
	switch {
	case params.RootURI != "":
		root = uriToPath(params.RootURI)
	case len(params.WorkspaceFolders) > 0 && params.WorkspaceFolders[0].URI != "":
		root = uriToPath(params.WorkspaceFolders[0].URI)
	case params.RootPath != "":
		root = params.RootPath
	}
	if root != "" {
		s.eng.SetWorkspaceRoot(root)
	}

	// Strictly advertise ONLY fixture-relevant providers so gopls is never interfered with (NFR-004).
	result := map[string]any{
		"capabilities": map[string]any{
			"textDocumentSync": map[string]any{
				"openClose": true,
				"change":    1, // Full text sync
			},
			"hoverProvider":      true,
			"definitionProvider": true,
			"inlayHintProvider":  true,
		},
		"serverInfo": map[string]any{
			"name":    "fixture-lens-lsp",
			"version": "0.1.0",
		},
	}
	_ = s.sendResult(msg.ID, result)
}

func (s *Server) handleDidOpen(raw json.RawMessage) {
	var params struct {
		TextDocument struct {
			URI  string `json:"uri"`
			Text string `json:"text"`
		} `json:"textDocument"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return
	}
	if path := uriToPath(params.TextDocument.URI); path != "" {
		s.eng.SetDocument(path, params.TextDocument.Text)
	}
}

func (s *Server) handleDidChange(raw json.RawMessage) {
	var params struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
		ContentChanges []struct {
			Text string `json:"text"`
		} `json:"contentChanges"`
	}
	if err := json.Unmarshal(raw, &params); err != nil || len(params.ContentChanges) == 0 {
		return
	}
	if path := uriToPath(params.TextDocument.URI); path != "" {
		last := params.ContentChanges[len(params.ContentChanges)-1]
		s.eng.SetDocument(path, last.Text)
	}
}

func (s *Server) handleDidClose(raw json.RawMessage) {
	var params struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return
	}
	if path := uriToPath(params.TextDocument.URI); path != "" {
		s.eng.DeleteDocument(path)
	}
}

func (s *Server) handleHover(msg rpcMessage) {
	var params struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
		Position lspPosition `json:"position"`
	}
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		_ = s.sendResult(msg.ID, nil)
		return
	}
	path := uriToPath(params.TextDocument.URI)
	if path == "" || !strings.HasSuffix(path, ".go") {
		_ = s.sendResult(msg.ID, nil)
		return
	}

	res, err := s.eng.Inspect(path, params.Position.Line, params.Position.Character, nil)
	if err != nil {
		s.logMessage(2, fmt.Sprintf("fixture-lens hover warning: %v", err))
		_ = s.sendResult(msg.ID, nil)
		return
	}
	if res == nil || res.Markdown == "" {
		_ = s.sendResult(msg.ID, nil)
		return
	}

	for _, sk := range res.Skipped {
		s.logMessage(2, fmt.Sprintf("fixture-lens skipped %s: %s", sk.RawPath, sk.Reason))
	}

	rng := toLSPRange(res.Range)
	_ = s.sendResult(msg.ID, &lspHover{
		Contents: lspMarkupContent{
			Kind:  "markdown",
			Value: res.Markdown,
		},
		Range: &rng,
	})
}

func (s *Server) handleInlayHint(msg rpcMessage) {
	var params struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
		Range lspRange `json:"range"`
	}
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		_ = s.sendResult(msg.ID, []lspInlayHint{})
		return
	}
	path := uriToPath(params.TextDocument.URI)
	if path == "" || !strings.HasSuffix(path, ".go") {
		_ = s.sendResult(msg.ID, []lspInlayHint{})
		return
	}

	items, err := s.eng.InlayHints(path, params.Range.Start.Line, params.Range.End.Line)
	if err != nil {
		s.logMessage(2, fmt.Sprintf("fixture-lens inlayHint warning: %v", err))
		_ = s.sendResult(msg.ID, []lspInlayHint{})
		return
	}

	out := make([]lspInlayHint, 0, len(items))
	for _, it := range items {
		out = append(out, lspInlayHint{
			Position:     lspPosition{Line: it.Line, Character: it.Character},
			Label:        it.Label,
			PaddingLeft:  it.PaddingLeft,
			PaddingRight: it.PaddingRight,
		})
	}
	_ = s.sendResult(msg.ID, out)
}

func (s *Server) handleDefinition(msg rpcMessage) {
	var params struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
		Position lspPosition `json:"position"`
	}
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		_ = s.sendResult(msg.ID, nil)
		return
	}
	path := uriToPath(params.TextDocument.URI)
	if path == "" || !strings.HasSuffix(path, ".go") {
		_ = s.sendResult(msg.ID, nil)
		return
	}

	locs, err := s.eng.Definition(path, params.Position.Line, params.Position.Character)
	if err != nil {
		s.logMessage(2, fmt.Sprintf("fixture-lens definition warning: %v", err))
		_ = s.sendResult(msg.ID, nil)
		return
	}
	if len(locs) == 0 {
		_ = s.sendResult(msg.ID, nil)
		return
	}

	lspLocs := make([]lspLocation, 0, len(locs))
	for _, l := range locs {
		lspLocs = append(lspLocs, lspLocation{
			URI: pathToURI(l.FilePath),
			Range: lspRange{
				Start: lspPosition{Line: l.Line, Character: l.Col},
				End:   lspPosition{Line: l.Line, Character: l.Col},
			},
		})
	}
	if len(lspLocs) == 1 {
		_ = s.sendResult(msg.ID, lspLocs[0])
		return
	}
	_ = s.sendResult(msg.ID, lspLocs)
}

func (s *Server) logMessage(msgType int, message string) {
	_ = s.writeFrame(rpcNotification{
		JSONRPC: "2.0",
		Method:  "window/logMessage",
		Params: map[string]any{
			"type":    msgType,
			"message": message,
		},
	})
}

func (s *Server) sendResult(id json.RawMessage, result any) error {
	return s.writeFrame(rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result:  result,
	})
}

func (s *Server) sendError(id json.RawMessage, code int, message string) error {
	return s.writeFrame(rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &rpcError{Code: code, Message: message},
	})
}

const (
	maxFrameBytes      = 32 << 20 // 32 MiB defensive cap for LSP Content-Length
	maxHeaderLineBytes = 8 << 10  // 8 KiB defensive cap for a single LSP header line
	maxHeaderLines     = 64
)

func (s *Server) readHeaderLine() (string, error) {
	var buf []byte
	for {
		chunk, err := s.reader.ReadSlice('\n')
		if len(buf)+len(chunk) > maxHeaderLineBytes {
			return "", fmt.Errorf("LSP header line exceeds maximum length (%d bytes)", maxHeaderLineBytes)
		}
		buf = append(buf, chunk...)
		if err == nil {
			return string(buf), nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) && len(buf) > 0 {
			return "", io.ErrUnexpectedEOF
		}
		return "", err
	}
}

func (s *Server) readFrame() ([]byte, error) {
	contentLen := -1
	headerCount := 0
	for {
		line, err := s.readHeaderLine()
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if contentLen >= 0 {
				break
			}
			if headerCount > 0 {
				return nil, errors.New("LSP frame missing Content-Length header")
			}
			continue
		}
		headerCount++
		if headerCount > maxHeaderLines {
			return nil, fmt.Errorf("LSP frame exceeds maximum header count (%d)", maxHeaderLines)
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			return nil, fmt.Errorf("malformed LSP header line")
		}
		name := strings.ToLower(strings.TrimSpace(line[:colon]))
		val := strings.TrimSpace(line[colon+1:])
		if name == "content-length" {
			n, err := strconv.Atoi(val)
			if err != nil || n < 0 {
				return nil, fmt.Errorf("invalid LSP Content-Length %q", val)
			}
			if n > maxFrameBytes {
				return nil, fmt.Errorf("LSP Content-Length %d exceeds maximum (%d bytes)", n, maxFrameBytes)
			}
			contentLen = n
		}
	}

	payload := make([]byte, contentLen)
	if _, err := io.ReadFull(s.reader, payload); err != nil {
		return nil, err
	}
	return payload, nil
}

func (s *Server) writeFrame(msg any) error {
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := fmt.Fprintf(s.writer, "Content-Length: %d\r\n\r\n", len(body)); err != nil {
		return err
	}
	_, err = s.writer.Write(body)
	return err
}

func toLSPRange(r analyzer.Range) lspRange {
	return lspRange{
		Start: lspPosition{Line: r.Start.Line, Character: r.Start.Col},
		End:   lspPosition{Line: r.End.Line, Character: r.End.Col},
	}
}

func uriToPath(rawURI string) string {
	if rawURI == "" {
		return ""
	}
	u, err := url.Parse(rawURI)
	if err != nil || u.Scheme != "file" {
		return ""
	}
	p := filepath.FromSlash(u.Path)
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(p)
}

func pathToURI(p string) string {
	abs, err := filepath.Abs(p)
	if err == nil {
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			abs = resolved
		}
	} else {
		abs = p
	}
	u := url.URL{
		Scheme: "file",
		Path:   filepath.ToSlash(abs),
	}
	return u.String()
}
