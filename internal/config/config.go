package config

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	ConfigFileName      = ".fixture-lens.yaml"
	DefaultMaxRows      = 10
	DefaultRelationHop  = 1
	MaxRelationHopLimit = 3
	DefaultHelperDepth  = 3
	MaxHelperDepthLimit = 5
	MaxConfigFileBytes  = 1 << 20 // 1 MiB defensive cap for .fixture-lens.yaml
)

type CustomLoader struct {
	Name       string `yaml:"name" json:"name"`
	ArgIndices []int  `yaml:"arg_indices" json:"arg_indices,omitempty"`
	MultiTable bool   `yaml:"multi_table" json:"multi_table"`
}

type RelationConfig struct {
	From       string `yaml:"from" json:"from"`
	To         string `yaml:"to" json:"to"`
	FromTable  string `yaml:"-" json:"from_table"`
	FromColumn string `yaml:"-" json:"from_column"`
	ToTable    string `yaml:"-" json:"to_table"`
	ToColumn   string `yaml:"-" json:"to_column"`
}

type Config struct {
	BaseDir          string
	HiddenColumns    []string
	MaxRows          int
	MaxRelationDepth int
	MaxHelperDepth   int
	MatchColumns     []string
	CustomLoaders    []CustomLoader
	Relations        []RelationConfig

	hiddenSet map[string]struct{}
}

type rawConfig struct {
	BaseDir          *string          `yaml:"base_dir"`
	HiddenColumns    *[]string        `yaml:"hidden_columns"`
	MaxRows          *int             `yaml:"max_rows"`
	MaxRelationDepth *int             `yaml:"max_relation_depth"`
	MaxHelperDepth   *int             `yaml:"max_helper_depth"`
	MatchColumns     *[]string        `yaml:"match_columns"`
	CustomLoaders    []CustomLoader   `yaml:"custom_loaders"`
	Relations        []RelationConfig `yaml:"relations"`
}

func Default() *Config {
	c := &Config{
		HiddenColumns:    []string{"created_at", "updated_at", "deleted_at"},
		MaxRows:          DefaultMaxRows,
		MaxRelationDepth: DefaultRelationHop,
		MaxHelperDepth:   DefaultHelperDepth,
		MatchColumns:     []string{"*"},
	}
	c.rebuildIndexes()
	return c
}

func (c *Config) rebuildIndexes() {
	c.hiddenSet = make(map[string]struct{}, len(c.HiddenColumns))
	for _, col := range c.HiddenColumns {
		c.hiddenSet[col] = struct{}{}
	}
}

func (c *Config) IsHiddenColumn(col string) bool {
	if c == nil {
		return false
	}
	_, ok := c.hiddenSet[col]
	return ok
}

func (c *Config) MatchesColumn(col string) bool {
	if c == nil || col == "" {
		return false
	}
	if c.IsHiddenColumn(col) {
		return false
	}
	for _, pattern := range c.MatchColumns {
		if pattern == "*" {
			return true
		}
		if matched, err := path.Match(pattern, col); err == nil && matched {
			return true
		}
	}
	return false
}

// Load searches upward from startDir (stopping at stopDir if non-empty) for .fixture-lens.yaml.
// If no config file is found, Default() is returned with no error.
func Load(startDir, stopDir string) (*Config, string, error) {
	cfgPath := findConfigFile(startDir, stopDir)
	if cfgPath == "" {
		return Default(), "", nil
	}
	data, err := readFileLimited(cfgPath, MaxConfigFileBytes)
	if err != nil {
		return Default(), filepath.Dir(cfgPath), err
	}
	cfg, err := Parse(data)
	if err != nil {
		return Default(), filepath.Dir(cfgPath), err
	}
	return cfg, filepath.Dir(cfgPath), nil
}

func readFileLimited(path string, maxBytes int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("config file exceeds maximum size (%d bytes)", maxBytes)
	}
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
		return nil, fmt.Errorf("config file exceeds maximum size (%d bytes)", maxBytes)
	}
	return data, nil
}

// Parse unmarshals YAML bytes into Config with defaults and limit clamping applied.
func Parse(data []byte) (*Config, error) {
	var raw rawConfig
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return Default(), err
	}
	cfg := Default()
	if raw.BaseDir != nil {
		cfg.BaseDir = strings.TrimSpace(*raw.BaseDir)
	}
	if raw.HiddenColumns != nil {
		cfg.HiddenColumns = append([]string(nil), (*raw.HiddenColumns)...)
	}
	if raw.MaxRows != nil && *raw.MaxRows > 0 {
		cfg.MaxRows = *raw.MaxRows
	}
	if raw.MaxRelationDepth != nil {
		d := *raw.MaxRelationDepth
		if d < 0 {
			d = 0
		}
		if d > MaxRelationHopLimit {
			d = MaxRelationHopLimit
		}
		cfg.MaxRelationDepth = d
	}
	if raw.MaxHelperDepth != nil {
		d := *raw.MaxHelperDepth
		if d < 0 {
			d = 0
		}
		if d > MaxHelperDepthLimit {
			d = MaxHelperDepthLimit
		}
		cfg.MaxHelperDepth = d
	}
	if raw.MatchColumns != nil && len(*raw.MatchColumns) > 0 {
		cfg.MatchColumns = append([]string(nil), (*raw.MatchColumns)...)
	}
	if len(raw.CustomLoaders) > 0 {
		cfg.CustomLoaders = append([]CustomLoader(nil), raw.CustomLoaders...)
	}
	for _, rel := range raw.Relations {
		ft, fc, ok1 := splitTableColumn(rel.From)
		tt, tc, ok2 := splitTableColumn(rel.To)
		if !ok1 || !ok2 {
			continue
		}
		cfg.Relations = append(cfg.Relations, RelationConfig{
			From:       rel.From,
			To:         rel.To,
			FromTable:  ft,
			FromColumn: fc,
			ToTable:    tt,
			ToColumn:   tc,
		})
	}
	cfg.rebuildIndexes()
	return cfg, nil
}

func splitTableColumn(spec string) (string, string, bool) {
	parts := strings.Split(strings.TrimSpace(spec), ".")
	if len(parts) != 2 {
		return "", "", false
	}
	tbl := strings.TrimSpace(parts[0])
	col := strings.TrimSpace(parts[1])
	if tbl == "" || col == "" {
		return "", "", false
	}
	return tbl, col, true
}

func findConfigFile(startDir, stopDir string) string {
	dir := cleanAbs(startDir)
	if dir == "" {
		return ""
	}
	stop := ""
	if stopDir != "" {
		stop = cleanAbs(stopDir)
		if !isSubOrEqual(stop, dir) {
			return ""
		}
	}
	for {
		cand := filepath.Join(dir, ConfigFileName)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			if stop != "" {
				resolved, err := filepath.EvalSymlinks(cand)
				if err == nil && isSubOrEqual(stop, resolved) {
					return resolved
				}
			} else {
				return cand
			}
		}
		if stop != "" && dir == stop {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

func isSubOrEqual(root, target string) bool {
	if root == "" || target == "" {
		return false
	}
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// FindModule walks upward from startDir looking for go.mod and returns (moduleRoot, modulePath).
func FindModule(startDir string) (string, string) {
	dir := cleanAbs(startDir)
	for {
		gomod := filepath.Join(dir, "go.mod")
		if info, err := os.Stat(gomod); err == nil && !info.IsDir() {
			modPath := parseModulePath(gomod)
			return dir, modPath
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", ""
}

func parseModulePath(goModPath string) string {
	f, err := os.Open(goModPath)
	if err != nil {
		return ""
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if strings.HasPrefix(line, "module ") {
			mod := strings.TrimSpace(strings.TrimPrefix(line, "module "))
			mod = strings.Trim(mod, `"`)
			return mod
		}
	}
	return ""
}

func cleanAbs(p string) string {
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return filepath.Clean(abs)
}
