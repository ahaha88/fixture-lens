package yamlidx

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

const (
	MaxYAMLFileBytes = 10 << 20 // 10 MiB defensive cap for YAML fixtures
	MaxCacheEntries  = 512

	maxYAMLNodeDepth  = 4
	maxYAMLNodeVisits = 64
	maxYAMLNodeBytes  = 256
)

type ColumnValue struct {
	Raw    string `json:"raw"`
	IsNull bool   `json:"is_null"`
}

type Row struct {
	Line    int                    `json:"line"`
	Columns []string               `json:"columns"`
	Values  map[string]ColumnValue `json:"values"`
}

type Table struct {
	Name       string   `json:"table"`
	FilePath   string   `json:"file_path"`
	RelPath    string   `json:"path"`
	KeyLine    int      `json:"key_line"`
	MultiTable bool     `json:"multi_table"`
	Columns    []string `json:"columns"`
	Rows       []Row    `json:"rows"`
}

type SkippedFile struct {
	FilePath string `json:"file_path,omitempty"`
	RelPath  string `json:"path,omitempty"`
	RawPath  string `json:"raw_path,omitempty"`
	Reason   string `json:"reason"`
	Blocked  bool   `json:"blocked,omitempty"`
}

type cacheKey struct {
	absPath    string
	multiTable bool
}

type cacheEntry struct {
	seq     uint64
	modTime time.Time
	size    int64
	tables  []*Table
	err     error
}

// Indexer parses fixture YAML files with yaml.v3 line tracking and caches by mtime+size.
type Indexer struct {
	mu    sync.RWMutex
	seq   uint64
	cache map[cacheKey]cacheEntry
}

func NewIndexer() *Indexer {
	return &Indexer{
		cache: make(map[cacheKey]cacheEntry),
	}
}

// CacheLen returns the current number of cached YAML entries (useful for testing bounds).
func (idx *Indexer) CacheLen() int {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return len(idx.cache)
}

var yamlLineRe = regexp.MustCompile(`line (\d+)`)

// LoadFile parses a single YAML file (single-table or multi-table) with mtime caching.
func (idx *Indexer) LoadFile(absPath, relBase string, multiTable bool) ([]*Table, error) {
	info, err := os.Stat(absPath)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("path is a directory: %s", absPath)
	}
	if info.Size() > MaxYAMLFileBytes {
		return nil, fmt.Errorf("YAML file exceeds maximum size (%d bytes)", MaxYAMLFileBytes)
	}

	key := cacheKey{absPath: absPath, multiTable: multiTable}
	idx.mu.RLock()
	if entry, ok := idx.cache[key]; ok && entry.modTime.Equal(info.ModTime()) && entry.size == info.Size() {
		idx.mu.RUnlock()
		return cloneTablesWithRelPath(entry.tables, relBase), entry.err
	}
	idx.mu.RUnlock()

	data, err := readFileLimited(absPath, MaxYAMLFileBytes)
	if err != nil {
		return nil, err
	}

	tables, parseErr := parseYAML(data, absPath, relBase, multiTable)

	idx.mu.Lock()
	if _, exists := idx.cache[key]; !exists && len(idx.cache) >= MaxCacheEntries {
		evictOldestCacheEntry(idx.cache)
	}
	idx.seq++
	idx.cache[key] = cacheEntry{
		seq:     idx.seq,
		modTime: info.ModTime(),
		size:    info.Size(),
		tables:  tables,
		err:     parseErr,
	}
	idx.mu.Unlock()

	return cloneTablesWithRelPath(tables, relBase), parseErr
}

func evictOldestCacheEntry(cache map[cacheKey]cacheEntry) {
	var oldestKey cacheKey
	var oldestSeq uint64
	first := true
	for k, v := range cache {
		if first || v.seq < oldestSeq {
			oldestKey = k
			oldestSeq = v.seq
			first = false
		}
	}
	if !first {
		delete(cache, oldestKey)
	}
}

func readFileLimited(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("YAML file exceeds maximum size (%d bytes)", maxBytes)
	}
	return data, nil
}

// IsYAMLFile returns true for .yaml or .yml filenames (case-insensitive).
func IsYAMLFile(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".yaml" || ext == ".yml"
}

func parseYAML(data []byte, absPath, relBase string, multiTable bool) ([]*Table, error) {
	text := string(data)
	if containsGoTemplate(text) {
		return nil, errors.New("Go template syntax is not supported")
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, formatYAMLError(err)
	}

	relPath := computeRelPath(absPath, relBase)

	// Empty file
	if doc.Kind == 0 || len(doc.Content) == 0 {
		if multiTable {
			return nil, nil
		}
		return []*Table{{
			Name:       tableNameFromPath(absPath),
			FilePath:   absPath,
			RelPath:    relPath,
			KeyLine:    1,
			MultiTable: false,
		}}, nil
	}

	root := doc.Content[0]
	if root.Kind == yaml.ScalarNode && root.Tag == "!!null" {
		if multiTable {
			return nil, nil
		}
		return []*Table{{
			Name:       tableNameFromPath(absPath),
			FilePath:   absPath,
			RelPath:    relPath,
			KeyLine:    1,
			MultiTable: false,
		}}, nil
	}

	if !multiTable {
		if root.Kind != yaml.SequenceNode {
			return nil, fmt.Errorf("expected YAML sequence (line %d)", max(1, root.Line))
		}
		rows, cols, err := parseRows(root)
		if err != nil {
			return nil, err
		}
		return []*Table{{
			Name:       tableNameFromPath(absPath),
			FilePath:   absPath,
			RelPath:    relPath,
			KeyLine:    1,
			MultiTable: false,
			Columns:    cols,
			Rows:       rows,
		}}, nil
	}

	// Multi-table YAML: mapping of table_name -> sequence of rows
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("expected YAML mapping for multi-table fixture (line %d)", max(1, root.Line))
	}

	var tables []*Table
	for i := 0; i+1 < len(root.Content); i += 2 {
		keyNode := root.Content[i]
		valNode := root.Content[i+1]
		tblName := strings.TrimSpace(keyNode.Value)
		if tblName == "" {
			continue
		}
		var rows []Row
		var cols []string
		if valNode.Kind == yaml.SequenceNode {
			var err error
			rows, cols, err = parseRows(valNode)
			if err != nil {
				return nil, err
			}
		} else if !(valNode.Kind == yaml.ScalarNode && valNode.Tag == "!!null") {
			return nil, fmt.Errorf("expected sequence for table %q (line %d)", tblName, max(1, valNode.Line))
		}
		tables = append(tables, &Table{
			Name:       tblName,
			FilePath:   absPath,
			RelPath:    relPath,
			KeyLine:    max(1, keyNode.Line),
			MultiTable: true,
			Columns:    cols,
			Rows:       rows,
		})
	}
	return tables, nil
}

func parseRows(seq *yaml.Node) ([]Row, []string, error) {
	var rows []Row
	var allCols []string
	seenCol := make(map[string]struct{})

	for _, elem := range seq.Content {
		if elem.Kind != yaml.MappingNode {
			return nil, nil, fmt.Errorf("expected mapping record in fixture list (line %d)", max(1, elem.Line))
		}
		row := Row{
			Line:   max(1, elem.Line),
			Values: make(map[string]ColumnValue, len(elem.Content)/2),
		}
		for i := 0; i+1 < len(elem.Content); i += 2 {
			k := elem.Content[i]
			v := elem.Content[i+1]
			colName := k.Value
			if _, ok := seenCol[colName]; !ok {
				seenCol[colName] = struct{}{}
				allCols = append(allCols, colName)
			}
			row.Columns = append(row.Columns, colName)
			row.Values[colName] = nodeToColumnValue(v)
		}
		rows = append(rows, row)
	}
	return rows, allCols, nil
}

func nodeToColumnValue(n *yaml.Node) ColumnValue {
	if n == nil {
		return ColumnValue{IsNull: true}
	}
	for hops := 0; n.Kind == yaml.AliasNode && n.Alias != nil && hops < 8; hops++ {
		n = n.Alias
	}
	switch n.Kind {
	case yaml.ScalarNode:
		if n.Tag == "!!null" {
			return ColumnValue{IsNull: true}
		}
		return ColumnValue{Raw: n.Value}
	case yaml.MappingNode, yaml.SequenceNode:
		return ColumnValue{Raw: formatBoundedYAMLNode(n)}
	default:
		return ColumnValue{Raw: n.Value}
	}
}

func formatBoundedYAMLNode(n *yaml.Node) string {
	var w boundedNodeWriter
	w.writeNode(n, 0)
	return w.buf.String()
}

type boundedNodeWriter struct {
	buf       strings.Builder
	visits    int
	truncated bool
}

func (w *boundedNodeWriter) writeStr(s string) bool {
	if w.truncated {
		return false
	}
	if w.buf.Len()+len(s) > maxYAMLNodeBytes {
		rem := maxYAMLNodeBytes - w.buf.Len()
		if rem > 0 {
			w.buf.WriteString(truncateUTF8Bytes(s, rem))
		}
		w.buf.WriteString("…")
		w.truncated = true
		return false
	}
	w.buf.WriteString(s)
	return true
}

func (w *boundedNodeWriter) writeNode(n *yaml.Node, depth int) {
	if w.truncated || n == nil {
		return
	}
	w.visits++
	if w.visits > maxYAMLNodeVisits {
		w.writeStr("…")
		w.truncated = true
		return
	}
	for hops := 0; n.Kind == yaml.AliasNode && n.Alias != nil && hops < 8; hops++ {
		n = n.Alias
	}
	switch n.Kind {
	case yaml.ScalarNode:
		if n.Tag == "!!null" {
			w.writeStr("null")
			return
		}
		if n.Tag == "!!int" || n.Tag == "!!float" || n.Tag == "!!bool" {
			w.writeStr(n.Value)
			return
		}
		val := n.Value
		if len(val) > maxYAMLNodeBytes {
			val = truncateUTF8Bytes(val, maxYAMLNodeBytes)
		}
		w.writeStr(strconv.Quote(val))
	case yaml.MappingNode:
		if depth >= maxYAMLNodeDepth {
			w.writeStr("{…}")
			return
		}
		if !w.writeStr("{") {
			return
		}
		for i := 0; i+1 < len(n.Content); i += 2 {
			if i > 0 {
				if !w.writeStr(",") {
					return
				}
			}
			k := n.Content[i]
			v := n.Content[i+1]
			kStr := k.Value
			if len(kStr) > maxYAMLNodeBytes {
				kStr = truncateUTF8Bytes(kStr, maxYAMLNodeBytes)
			}
			if !w.writeStr(strconv.Quote(kStr) + ":") {
				return
			}
			w.writeNode(v, depth+1)
			if w.truncated {
				return
			}
		}
		w.writeStr("}")
	case yaml.SequenceNode:
		if depth >= maxYAMLNodeDepth {
			w.writeStr("[…]")
			return
		}
		if !w.writeStr("[") {
			return
		}
		for i, elem := range n.Content {
			if i > 0 {
				if !w.writeStr(",") {
					return
				}
			}
			w.writeNode(elem, depth+1)
			if w.truncated {
				return
			}
		}
		w.writeStr("]")
	default:
		w.writeStr(strconv.Quote(n.Value))
	}
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

func containsGoTemplate(text string) bool {
	openIdx := strings.Index(text, "{{")
	if openIdx < 0 {
		return false
	}
	return strings.Index(text[openIdx+2:], "}}") >= 0
}

func formatYAMLError(err error) error {
	msg := err.Error()
	if m := yamlLineRe.FindStringSubmatch(msg); len(m) == 2 {
		return fmt.Errorf("invalid YAML syntax (line %s)", m[1])
	}
	return fmt.Errorf("invalid YAML syntax: %s", msg)
}

func tableNameFromPath(absPath string) string {
	base := filepath.Base(absPath)
	ext := filepath.Ext(base)
	return strings.TrimSuffix(base, ext)
}

func computeRelPath(absPath, relBase string) string {
	if relBase != "" {
		if rel, err := filepath.Rel(relBase, absPath); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(absPath)
}

func cloneTablesWithRelPath(tables []*Table, relBase string) []*Table {
	if len(tables) == 0 {
		return nil
	}
	out := make([]*Table, len(tables))
	for i, t := range tables {
		cp := *t
		cp.RelPath = computeRelPath(t.FilePath, relBase)
		out[i] = &cp
	}
	return out
}
