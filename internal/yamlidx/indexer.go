package yamlidx

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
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
	modTime time.Time
	size    int64
	tables  []*Table
	err     error
}

// Indexer parses fixture YAML files with yaml.v3 line tracking and caches by mtime+size.
type Indexer struct {
	mu    sync.RWMutex
	cache map[cacheKey]cacheEntry
}

func NewIndexer() *Indexer {
	return &Indexer{
		cache: make(map[cacheKey]cacheEntry),
	}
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

	key := cacheKey{absPath: absPath, multiTable: multiTable}
	idx.mu.RLock()
	if entry, ok := idx.cache[key]; ok && entry.modTime.Equal(info.ModTime()) && entry.size == info.Size() {
		idx.mu.RUnlock()
		return cloneTablesWithRelPath(entry.tables, relBase), entry.err
	}
	idx.mu.RUnlock()

	data, err := os.ReadFile(absPath)
	if err != nil {
		return nil, err
	}

	tables, parseErr := parseYAML(data, absPath, relBase, multiTable)

	idx.mu.Lock()
	idx.cache[key] = cacheEntry{
		modTime: info.ModTime(),
		size:    info.Size(),
		tables:  tables,
		err:     parseErr,
	}
	idx.mu.Unlock()

	return cloneTablesWithRelPath(tables, relBase), parseErr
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
	if n.Kind == yaml.AliasNode && n.Alias != nil {
		n = n.Alias
	}
	switch n.Kind {
	case yaml.ScalarNode:
		if n.Tag == "!!null" {
			return ColumnValue{IsNull: true}
		}
		return ColumnValue{Raw: n.Value}
	case yaml.MappingNode, yaml.SequenceNode:
		var anyVal any
		if err := n.Decode(&anyVal); err == nil {
			if b, err := json.Marshal(anyVal); err == nil {
				return ColumnValue{Raw: string(b)}
			}
		}
		return ColumnValue{Raw: fmt.Sprintf("<%v>", n.Kind)}
	default:
		return ColumnValue{Raw: n.Value}
	}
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
