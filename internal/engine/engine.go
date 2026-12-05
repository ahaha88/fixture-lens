package engine

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/fixture-lens/fixture-lens/internal/analyzer"
	"github.com/fixture-lens/fixture-lens/internal/boundary"
	"github.com/fixture-lens/fixture-lens/internal/config"
	"github.com/fixture-lens/fixture-lens/internal/relations"
	"github.com/fixture-lens/fixture-lens/internal/render"
	"github.com/fixture-lens/fixture-lens/internal/yamlidx"
)

type Engine struct {
	mu            sync.RWMutex
	workspaceRoot string
	indexer       *yamlidx.Indexer
	docs          map[string]string
	analyzers     map[string]*analyzer.Analyzer
}

type FixtureEntry struct {
	Table   string `json:"table"`
	Path    string `json:"path"`
	Rows    int    `json:"rows"`
	Scope   string `json:"scope"`
	Line    int    `json:"line"`
	Helper  string `json:"helper,omitempty"`
}

type ListResult struct {
	File     string                `json:"file"`
	Fixtures []FixtureEntry        `json:"fixtures"`
	Skipped  []yamlidx.SkippedFile `json:"skipped,omitempty"`
}

type InspectResult struct {
	Kind     string                `json:"kind"` // "path" | "helper" | "value" | "blocked" | "none"
	Markdown string                `json:"markdown"`
	Range    analyzer.Range        `json:"range"`
	Tables   []*yamlidx.Table      `json:"tables,omitempty"`
	Matches  []render.ValueMatch   `json:"matches,omitempty"`
	Skipped  []yamlidx.SkippedFile `json:"skipped,omitempty"`
}

type InlayHintItem struct {
	Line         int
	Character    int
	Label        string
	PaddingLeft  bool
	PaddingRight bool
}

type DefLocation struct {
	FilePath string
	Line     int // 0-based
	Col      int // 0-based
}

func New(workspaceRoot string) *Engine {
	return &Engine{
		workspaceRoot: normalizeAbs(workspaceRoot),
		indexer:       yamlidx.NewIndexer(),
		docs:          make(map[string]string),
		analyzers:     make(map[string]*analyzer.Analyzer),
	}
}

func (e *Engine) SetWorkspaceRoot(root string) {
	e.mu.Lock()
	e.workspaceRoot = normalizeAbs(root)
	e.mu.Unlock()
}

func (e *Engine) SetDocument(filePath, content string) {
	norm := normalizeAbs(filePath)
	e.mu.Lock()
	e.docs[norm] = content
	e.mu.Unlock()
}

func (e *Engine) DeleteDocument(filePath string) {
	norm := normalizeAbs(filePath)
	e.mu.Lock()
	delete(e.docs, norm)
	e.mu.Unlock()
}

func (e *Engine) getDocumentContent(absPath string) (string, error) {
	e.mu.RLock()
	if txt, ok := e.docs[absPath]; ok {
		e.mu.RUnlock()
		return txt, nil
	}
	e.mu.RUnlock()

	info, err := os.Stat(absPath)
	if err != nil {
		return "", err
	}
	if info.Size() > analyzer.MaxGoFileBytes {
		return "", fmt.Errorf("Go file exceeds maximum size (%d bytes)", analyzer.MaxGoFileBytes)
	}
	f, err := os.Open(absPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, analyzer.MaxGoFileBytes+1))
	if err != nil {
		return "", err
	}
	if int64(len(data)) > analyzer.MaxGoFileBytes {
		return "", fmt.Errorf("Go file exceeds maximum size (%d bytes)", analyzer.MaxGoFileBytes)
	}
	return string(data), nil
}

type fileContext struct {
	absFile   string
	fileDir   string
	wsRoot    string
	modRoot   string
	modPath   string
	relBase   string
	cfg       *config.Config
	baseDir   string
	guard     *boundary.Guard
	analysis  *analyzer.FileAnalysis
}

func (e *Engine) prepareContext(filePath string, contentOverride *string) (*fileContext, error) {
	absFile := normalizeAbs(filePath)
	var content string
	if contentOverride != nil {
		content = *contentOverride
	} else {
		var err error
		content, err = e.getDocumentContent(absFile)
		if err != nil {
			return nil, err
		}
	}

	fileDir := filepath.Dir(absFile)
	modRoot, modPath := config.FindModule(fileDir)

	e.mu.RLock()
	wsRoot := e.workspaceRoot
	e.mu.RUnlock()

	if wsRoot == "" {
		if modRoot != "" {
			wsRoot = modRoot
		} else {
			wsRoot = fileDir
		}
	}

	stopDir := wsRoot
	if modRoot != "" && isSubOrEqual(modRoot, fileDir) {
		stopDir = modRoot
	}
	cfg, cfgDir, _ := config.Load(fileDir, stopDir)
	if cfgDir == "" && wsRoot != stopDir {
		cfg, cfgDir, _ = config.Load(fileDir, wsRoot)
	}

	// Construct boundary Guard strictly from (wsRoot, modRoot); never expand guard roots with repo-local base_dir.
	guard := boundary.New(wsRoot, modRoot)

	resolvedBaseDir := ""
	if cfg.BaseDir != "" {
		var candBaseDir string
		if filepath.IsAbs(cfg.BaseDir) {
			candBaseDir = cfg.BaseDir
		} else {
			anchor := cfgDir
			if anchor == "" {
				anchor = wsRoot
			}
			candBaseDir = filepath.Join(anchor, filepath.FromSlash(cfg.BaseDir))
		}
		if guard.IsWithin(candBaseDir) {
			resolvedBaseDir = normalizeAbs(candBaseDir)
		}
	}

	relBase := wsRoot
	if modRoot != "" && isSubOrEqual(modRoot, absFile) {
		relBase = modRoot
	}

	anKey := modRoot + "|" + modPath
	e.mu.Lock()
	an, ok := e.analyzers[anKey]
	if !ok {
		an = analyzer.New(modRoot, modPath, cfg)
		e.analyzers[anKey] = an
	} else {
		an.SetConfig(cfg)
	}
	e.mu.Unlock()

	analysis := an.AnalyzeFile(absFile, content)

	return &fileContext{
		absFile:  absFile,
		fileDir:  fileDir,
		wsRoot:   wsRoot,
		modRoot:  modRoot,
		modPath:  modPath,
		relBase:  relBase,
		cfg:      cfg,
		baseDir:  resolvedBaseDir,
		guard:    guard,
		analysis: analysis,
	}, nil
}

// ListFixtures returns all discovered fixtures across the file (for CLI `list-fixtures`).
func (e *Engine) ListFixtures(filePath string, contentOverride *string) (*ListResult, error) {
	ctx, err := e.prepareContext(filePath, contentOverride)
	if err != nil {
		return nil, err
	}

	relFile := computeRel(ctx.absFile, ctx.relBase)
	out := &ListResult{File: relFile}

	type entryKey struct {
		table string
		path  string
		scope string
	}
	seen := make(map[entryKey]bool)

	for _, ld := range ctx.analysis.Loads {
		tables, skipped := e.resolveLoad(ctx, ld)
		out.Skipped = append(out.Skipped, skipped...)
		helperName := ""
		if ld.HelperTrace != nil {
			helperName = ld.HelperTrace.CallName
		}
		for _, tbl := range tables {
			k := entryKey{table: tbl.Name, path: tbl.RelPath, scope: ld.ScopeName}
			if seen[k] {
				continue
			}
			seen[k] = true
			out.Fixtures = append(out.Fixtures, FixtureEntry{
				Table:  tbl.Name,
				Path:   tbl.RelPath,
				Rows:   len(tbl.Rows),
				Scope:  ld.ScopeName,
				Line:   ld.CallLine + 1,
				Helper: helperName,
			})
		}
	}

	return out, nil
}

// FormatListMarkdown renders ListResult as a clean GFM table.
func FormatListMarkdown(res *ListResult) string {
	if res == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "### Fixtures in `%s`\n\n", render.SanitizeInlineCode(res.File))
	if len(res.Fixtures) == 0 {
		b.WriteString("_No fixtures found._\n")
	} else {
		b.WriteString("| table | file | rows | scope |\n")
		b.WriteString("| :--- | :--- | :--- | :--- |\n")
		for _, f := range res.Fixtures {
			fmt.Fprintf(&b, "| %s | %s | %d | %s |\n",
				render.SanitizeTableCell(f.Table),
				render.SanitizeTableCell(f.Path),
				f.Rows,
				render.SanitizeTableCell(f.Scope))
		}
	}
	if len(res.Skipped) > 0 {
		b.WriteString("\n")
		for _, sk := range res.Skipped {
			b.WriteString(render.FormatWarningCallout(sk) + "\n")
		}
	}
	return strings.TrimSpace(b.String()) + "\n"
}

// Inspect inspects a 0-based (line0, col0) position in filePath (shared by CLI `inspect` and LSP `hover`).
func (e *Engine) Inspect(filePath string, line0, col0 int, contentOverride *string) (*InspectResult, error) {
	ctx, err := e.prepareContext(filePath, contentOverride)
	if err != nil {
		return nil, err
	}

	tgt := ctx.analysis.TargetAt(line0, col0)
	if tgt == nil {
		return nil, nil
	}

	switch tgt.Kind {
	case analyzer.TargetPathArg:
		tables, skipped := e.resolvePathArg(ctx, *tgt.PathArg)
		if len(tables) == 0 && len(skipped) == 0 {
			return nil, nil
		}
		kind := "path"
		if len(tables) == 0 && len(skipped) > 0 && skipped[0].Blocked {
			kind = "blocked"
		}
		return &InspectResult{
			Kind:     kind,
			Markdown: render.PathHover(nil, tables, skipped, ctx.cfg),
			Range:    tgt.Range,
			Tables:   tables,
			Skipped:  skipped,
		}, nil

	case analyzer.TargetLoad:
		tables, skipped := e.resolveLoad(ctx, tgt.Load)
		if len(tables) == 0 && len(skipped) == 0 {
			return nil, nil
		}
		kind := "path"
		if len(tables) == 0 && len(skipped) > 0 && skipped[0].Blocked {
			kind = "blocked"
		}
		return &InspectResult{
			Kind:     kind,
			Markdown: render.PathHover(nil, tables, skipped, ctx.cfg),
			Range:    tgt.Range,
			Tables:   tables,
			Skipped:  skipped,
		}, nil

	case analyzer.TargetHelper:
		tables, skipped := e.resolveLoad(ctx, tgt.Load)
		if len(tables) == 0 && len(skipped) == 0 {
			return nil, nil
		}
		return &InspectResult{
			Kind:     "helper",
			Markdown: render.PathHover(tgt.Load.HelperTrace, tables, skipped, ctx.cfg),
			Range:    tgt.Range,
			Tables:   tables,
			Skipped:  skipped,
		}, nil

	case analyzer.TargetValue:
		scopeLoads := ctx.analysis.ActiveLoadsForScope(tgt.Scope)
		if len(scopeLoads) == 0 {
			return nil, nil
		}
		scopeTables := e.resolveScopeTables(ctx, scopeLoads)
		if len(scopeTables) == 0 {
			return nil, nil
		}
		matches := findValueMatches(tgt.Value, tgt.Scope, scopeTables, ctx.cfg)
		if len(matches) == 0 {
			return nil, nil
		}
		return &InspectResult{
			Kind:     "value",
			Markdown: render.ValueHover(matches, ctx.cfg),
			Range:    tgt.Range,
			Matches:  matches,
		}, nil
	}

	return nil, nil
}

// InlayHints computes end-of-line fixture count hints within [startLine0, endLine0].
func (e *Engine) InlayHints(filePath string, startLine0, endLine0 int) ([]InlayHintItem, error) {
	ctx, err := e.prepareContext(filePath, nil)
	if err != nil {
		return nil, err
	}

	type lineAgg struct {
		tables     []*yamlidx.Table
		seenTbl    map[string]bool
		hasSkipped bool
	}
	byLine := make(map[int]*lineAgg)
	var lineOrder []int

	for _, ld := range ctx.analysis.Loads {
		if ld.CallLine < startLine0 || ld.CallLine > endLine0 {
			continue
		}
		agg, ok := byLine[ld.CallLine]
		if !ok {
			agg = &lineAgg{seenTbl: make(map[string]bool)}
			byLine[ld.CallLine] = agg
			lineOrder = append(lineOrder, ld.CallLine)
		}
		tables, skipped := e.resolveLoad(ctx, ld)
		if len(skipped) > 0 {
			agg.hasSkipped = true
		}
		for _, t := range tables {
			k := t.Name + "|" + t.FilePath
			if !agg.seenTbl[k] {
				agg.seenTbl[k] = true
				agg.tables = append(agg.tables, t)
			}
		}
	}

	sort.Ints(lineOrder)

	hints := make([]InlayHintItem, 0, len(lineOrder))
	for _, line := range lineOrder {
		agg := byLine[line]
		label := render.FormatInlayHint(agg.tables, agg.hasSkipped)
		if label == "" {
			continue
		}
		charPos := 0
		if line >= 0 && line < len(ctx.analysis.Lines) {
			charPos = len(strings.TrimRight(ctx.analysis.Lines[line], "\r"))
		}
		hints = append(hints, InlayHintItem{
			Line:         line,
			Character:    charPos,
			Label:        label,
			PaddingLeft:  true,
			PaddingRight: false,
		})
	}
	return hints, nil
}

// Definition resolves Go-to-Definition targets in YAML files for a 0-based (line0, col0) position.
func (e *Engine) Definition(filePath string, line0, col0 int) ([]DefLocation, error) {
	ctx, err := e.prepareContext(filePath, nil)
	if err != nil {
		return nil, err
	}

	tgt := ctx.analysis.TargetAt(line0, col0)
	if tgt == nil {
		return nil, nil
	}

	switch tgt.Kind {
	case analyzer.TargetPathArg:
		tables, _ := e.resolvePathArg(ctx, *tgt.PathArg)
		return tablesToDefLocations(tables), nil

	case analyzer.TargetLoad, analyzer.TargetHelper:
		tables, _ := e.resolveLoad(ctx, tgt.Load)
		return tablesToDefLocations(tables), nil

	case analyzer.TargetValue:
		scopeLoads := ctx.analysis.ActiveLoadsForScope(tgt.Scope)
		if len(scopeLoads) == 0 {
			return nil, nil
		}
		scopeTables := e.resolveScopeTables(ctx, scopeLoads)
		return findValueDefLocations(tgt.Value, scopeTables, ctx.cfg), nil
	}
	return nil, nil
}

func (e *Engine) resolveLoad(ctx *fileContext, ld *analyzer.FixtureLoad) ([]*yamlidx.Table, []yamlidx.SkippedFile) {
	var allTables []*yamlidx.Table
	var allSkipped []yamlidx.SkippedFile
	seen := make(map[string]bool)

	for _, pa := range ld.PathArgs {
		tables, skipped := e.resolvePathArg(ctx, pa)
		for _, t := range tables {
			k := t.FilePath + "|" + t.Name
			if !seen[k] {
				seen[k] = true
				allTables = append(allTables, t)
			}
		}
		allSkipped = append(allSkipped, skipped...)
	}
	return allTables, allSkipped
}

func (e *Engine) resolvePathArg(ctx *fileContext, pa analyzer.PathArg) ([]*yamlidx.Table, []yamlidx.SkippedFile) {
	searchBases := []string{ctx.fileDir, pa.OriginDir, ctx.baseDir, ctx.modRoot, ctx.wsRoot}
	resolved, allowed, found := ctx.guard.Resolve(pa.RawPath, searchBases)
	if !allowed {
		return nil, []yamlidx.SkippedFile{{
			RawPath: pa.RawPath,
			RelPath: pa.RawPath,
			Reason:  "outside workspace/module boundary (NFR-003)",
			Blocked: true,
		}}
	}
	if !found {
		return nil, []yamlidx.SkippedFile{{
			RawPath: pa.RawPath,
			RelPath: pa.RawPath,
			Reason:  "fixture path not found",
		}}
	}

	info, err := os.Stat(resolved)
	if err != nil {
		return nil, []yamlidx.SkippedFile{{
			FilePath: resolved,
			RawPath:  pa.RawPath,
			RelPath:  computeRel(resolved, ctx.relBase),
			Reason:   err.Error(),
		}}
	}

	if info.IsDir() {
		entries, err := os.ReadDir(resolved)
		if err != nil {
			return nil, []yamlidx.SkippedFile{{
				FilePath: resolved,
				RawPath:  pa.RawPath,
				RelPath:  computeRel(resolved, ctx.relBase),
				Reason:   err.Error(),
			}}
		}
		var names []string
		for _, entry := range entries {
			if !entry.IsDir() && yamlidx.IsYAMLFile(entry.Name()) {
				names = append(names, entry.Name())
			}
		}
		sort.Strings(names)

		var tables []*yamlidx.Table
		var skipped []yamlidx.SkippedFile
		for _, name := range names {
			child := filepath.Join(resolved, name)
			if !ctx.guard.IsWithin(child) {
				skipped = append(skipped, yamlidx.SkippedFile{
					FilePath: child,
					RawPath:  pa.RawPath,
					RelPath:  computeRel(child, ctx.relBase),
					Reason:   "outside workspace/module boundary (NFR-003)",
					Blocked:  true,
				})
				continue
			}
			loaded, err := e.indexer.LoadFile(child, ctx.relBase, pa.MultiTable)
			if err != nil {
				skipped = append(skipped, yamlidx.SkippedFile{
					FilePath: child,
					RawPath:  pa.RawPath,
					RelPath:  computeRel(child, ctx.relBase),
					Reason:   err.Error(),
				})
				continue
			}
			tables = append(tables, loaded...)
		}
		return tables, skipped
	}

	loaded, err := e.indexer.LoadFile(resolved, ctx.relBase, pa.MultiTable)
	if err != nil {
		return nil, []yamlidx.SkippedFile{{
			FilePath: resolved,
			RawPath:  pa.RawPath,
			RelPath:  computeRel(resolved, ctx.relBase),
			Reason:   err.Error(),
		}}
	}
	return loaded, nil
}

func (e *Engine) resolveScopeTables(ctx *fileContext, loads []*analyzer.FixtureLoad) []*yamlidx.Table {
	var tables []*yamlidx.Table
	seen := make(map[string]bool)
	for _, ld := range loads {
		ts, _ := e.resolveLoad(ctx, ld)
		for _, t := range ts {
			k := t.FilePath + "|" + t.Name
			if !seen[k] {
				seen[k] = true
				tables = append(tables, t)
			}
		}
	}
	return tables
}

type rawCandidate struct {
	table    *yamlidx.Table
	row      yamlidx.Row
	col      string
	priority int // 0 = id, 1 = regular col, 2 = FK col
}

func findValueMatches(val string, sc *analyzer.Scope, scopeTables []*yamlidx.Table, cfg *config.Config) []render.ValueMatch {
	explicitFKCols := make(map[string]bool)
	for _, rel := range cfg.Relations {
		explicitFKCols[rel.FromTable+"."+rel.FromColumn] = true
	}

	var candidates []rawCandidate
	for _, tbl := range scopeTables {
		for _, row := range tbl.Rows {
			matchedCol := ""
			bestPrio := 99
			for _, col := range tbl.Columns {
				if !cfg.MatchesColumn(col) {
					continue
				}
				cv, ok := row.Values[col]
				if !ok || cv.IsNull || cv.Raw != val {
					continue
				}
				p := columnMatchPriority(tbl.Name, col, explicitFKCols)
				if p < bestPrio {
					bestPrio = p
					matchedCol = col
				}
			}
			if matchedCol != "" {
				candidates = append(candidates, rawCandidate{
					table:    tbl,
					row:      row,
					col:      matchedCol,
					priority: bestPrio,
				})
			}
		}
	}

	if len(candidates) == 0 {
		return nil
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].priority != candidates[j].priority {
			return candidates[i].priority < candidates[j].priority
		}
		if candidates[i].table.Name != candidates[j].table.Name {
			return candidates[i].table.Name < candidates[j].table.Name
		}
		return candidates[i].row.Line < candidates[j].row.Line
	})

	scopeName := ""
	if sc != nil {
		scopeName = sc.Name
	}

	type rowID struct {
		table string
		file  string
		line  int
	}
	alreadyDisplayed := make(map[rowID]bool)

	var matches []render.ValueMatch
	for _, cand := range candidates {
		rid := rowID{table: cand.table.Name, file: cand.table.FilePath, line: cand.row.Line}
		// Avoid repeating secondary FK rows that are already shown as Related records of a primary match.
		if cand.priority == 2 && alreadyDisplayed[rid] {
			continue
		}
		relGroups := relations.Resolve(cand.table, cand.row, scopeTables, cfg.Relations, cfg.MaxRelationDepth)
		alreadyDisplayed[rid] = true
		for _, rg := range relGroups {
			for _, rr := range rg.Rows {
				alreadyDisplayed[rowID{table: rg.TargetTable.Name, file: rg.TargetTable.FilePath, line: rr.Line}] = true
			}
		}
		matches = append(matches, render.ValueMatch{
			Table:     cand.table,
			Row:       cand.row,
			Column:    cand.col,
			Value:     val,
			ScopeName: scopeName,
			Related:   relGroups,
		})
	}
	return matches
}

func columnMatchPriority(tableName, col string, explicitFKCols map[string]bool) int {
	if col == "id" {
		return 0
	}
	if explicitFKCols[tableName+"."+col] || strings.HasSuffix(col, "_id") {
		return 2
	}
	return 1
}

func findValueDefLocations(val string, scopeTables []*yamlidx.Table, cfg *config.Config) []DefLocation {
	type locKey struct {
		file string
		line int
	}
	seen := make(map[locKey]bool)
	var locs []DefLocation

	for _, tbl := range scopeTables {
		for _, row := range tbl.Rows {
			matched := false
			for _, col := range tbl.Columns {
				if !cfg.MatchesColumn(col) {
					continue
				}
				cv, ok := row.Values[col]
				if ok && !cv.IsNull && cv.Raw == val {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
			line0 := max(0, row.Line-1)
			k := locKey{file: tbl.FilePath, line: line0}
			if !seen[k] {
				seen[k] = true
				locs = append(locs, DefLocation{FilePath: tbl.FilePath, Line: line0, Col: 0})
			}
		}
	}

	sort.Slice(locs, func(i, j int) bool {
		if locs[i].FilePath != locs[j].FilePath {
			return locs[i].FilePath < locs[j].FilePath
		}
		return locs[i].Line < locs[j].Line
	})
	return locs
}

func tablesToDefLocations(tables []*yamlidx.Table) []DefLocation {
	type locKey struct {
		file string
		line int
	}
	seen := make(map[locKey]bool)
	var locs []DefLocation
	for _, t := range tables {
		line0 := 0
		if t.MultiTable {
			line0 = max(0, t.KeyLine-1)
		}
		k := locKey{file: t.FilePath, line: line0}
		if !seen[k] {
			seen[k] = true
			locs = append(locs, DefLocation{FilePath: t.FilePath, Line: line0, Col: 0})
		}
	}
	sort.Slice(locs, func(i, j int) bool {
		if locs[i].FilePath != locs[j].FilePath {
			return locs[i].FilePath < locs[j].FilePath
		}
		return locs[i].Line < locs[j].Line
	})
	return locs
}

func normalizeAbs(p string) string {
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(abs)
}

func computeRel(absPath, relBase string) string {
	if relBase != "" {
		if rel, err := filepath.Rel(relBase, absPath); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(absPath)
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
