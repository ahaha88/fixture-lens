package analyzer

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fixture-lens/fixture-lens/internal/config"
)

const (
	MaxGoFileBytes    = 16 << 20 // 16 MiB defensive cap for Go source files
	MaxGoCacheEntries = 512
)

type Position struct {
	Line int // 0-based
	Col  int // 0-based (byte/UTF-8 column on line)
}

type Range struct {
	Start Position
	End   Position
}

func (r Range) Contains(line, col int) bool {
	if line < r.Start.Line || line > r.End.Line {
		return false
	}
	if line == r.Start.Line && col < r.Start.Col {
		return false
	}
	if line == r.End.Line && col > r.End.Col {
		return false
	}
	return true
}

type LoadKind string

const (
	LoadDirectory        LoadKind = "directory"
	LoadFiles            LoadKind = "files"
	LoadPaths            LoadKind = "paths"
	LoadFilesMultiTables LoadKind = "files_multi_tables"
	LoadCustom           LoadKind = "custom"
)

type PathArg struct {
	RawPath    string
	Range      Range
	OriginDir  string
	Kind       LoadKind
	MultiTable bool
}

type HelperTrace struct {
	CallName   string
	DefFile    string
	DefRelPath string
	DefLine    int // 1-based
	RawTarget  string
}

type FixtureLoad struct {
	Kind        LoadKind
	MultiTable  bool
	CallLine    int // 0-based line in test file
	CallRange   Range
	PathArgs    []PathArg
	HelperTrace *HelperTrace
	ScopeID     int
	ScopeName   string
}

type Scope struct {
	ID         int
	Name       string
	IsTestMain bool
	ParentID   int // -1 if root
	Range      Range
	Node       ast.Node
	LocalEnv   map[string]string
}

type TargetKind int

const (
	TargetNone TargetKind = iota
	TargetPathArg
	TargetLoad
	TargetHelper
	TargetValue
)

type CursorTarget struct {
	Kind    TargetKind
	Range   Range
	Load    *FixtureLoad
	PathArg *PathArg
	Value   string
	Scope   *Scope
}

type FileAnalysis struct {
	FilePath    string
	Content     string
	Lines       []string
	Scopes      []*Scope
	Loads       []*FixtureLoad
	MainLoads   []*FixtureLoad
	PackageEnv  map[string]string
	fset        *token.FileSet
	astFile     *ast.File
	scopeByID   map[int]*Scope
	valueTokens []valueToken
}

type valueToken struct {
	rng     Range
	value   string
	scopeID int
}

type parsedGoCacheEntry struct {
	seq     uint64
	modTime time.Time
	size    int64
	fset    *token.FileSet
	file    *ast.File
}

type Analyzer struct {
	moduleRoot string
	modulePath string
	cfg        *config.Config

	mu      sync.RWMutex
	seq     uint64
	goCache map[string]parsedGoCacheEntry
}

func New(moduleRoot, modulePath string, cfg *config.Config) *Analyzer {
	if cfg == nil {
		cfg = config.Default()
	}
	return &Analyzer{
		moduleRoot: moduleRoot,
		modulePath: modulePath,
		cfg:        cfg,
		goCache:    make(map[string]parsedGoCacheEntry),
	}
}

func (a *Analyzer) SetConfig(cfg *config.Config) {
	if cfg == nil {
		cfg = config.Default()
	}
	a.mu.Lock()
	a.cfg = cfg
	a.mu.Unlock()
}

func (a *Analyzer) getConfig() *config.Config {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.cfg
}

// GoCacheLen returns the number of cached parsed Go AST entries.
func (a *Analyzer) GoCacheLen() int {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return len(a.goCache)
}

// AnalyzeFile parses the given Go file content and extracts scopes, fixture loads (including cross-package helpers),
// and value tokens for hover/definition lookup. Resilient to syntax errors (NFR-006).
func (a *Analyzer) AnalyzeFile(filePath, content string) *FileAnalysis {
	return a.analyzeFile(filePath, content, true)
}

func (a *Analyzer) analyzeFile(filePath, content string, scanSiblingTestMain bool) *FileAnalysis {
	res := &FileAnalysis{
		FilePath:   filePath,
		Content:    content,
		Lines:      strings.Split(content, "\n"),
		PackageEnv: make(map[string]string),
		scopeByID:  make(map[int]*Scope),
	}

	if int64(len(content)) > MaxGoFileBytes {
		return res
	}

	fset := token.NewFileSet()
	file, _ := parser.ParseFile(fset, filePath, content, parser.ParseComments|parser.AllErrors)
	if file == nil {
		return res
	}
	res.fset = fset
	res.astFile = file

	fileDir := filepath.Dir(filePath)
	imports := collectImports(file)

	// Collect package-level const/var bindings from sibling files in same dir, then current file (current wins).
	pkgEnv := a.collectPackageEnv(fileDir, filePath, file)
	res.PackageEnv = pkgEnv

	// Build scope tree for top-level functions and nested t.Run calls.
	nextScopeID := 1
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil || fn.Name == nil {
			continue
		}
		sc := &Scope{
			ID:         nextScopeID,
			Name:       fn.Name.Name,
			IsTestMain: fn.Name.Name == "TestMain",
			ParentID:   -1,
			Range:      nodeRange(fset, fn),
			Node:       fn.Body,
			LocalEnv:   cloneMap(pkgEnv),
		}
		nextScopeID++
		res.Scopes = append(res.Scopes, sc)
		res.scopeByID[sc.ID] = sc

		a.analyzeBlock(res, fset, fileDir, imports, fn.Body, sc, &nextScopeID)
	}

	// Collect TestMain loads from current file or sibling *_test.go files (non-recursive).
	for _, ld := range res.Loads {
		if sc := res.scopeByID[ld.ScopeID]; sc != nil && sc.IsTestMain {
			res.MainLoads = append(res.MainLoads, ld)
		}
	}
	if scanSiblingTestMain && len(res.MainLoads) == 0 {
		res.MainLoads = a.collectSiblingTestMainLoads(fileDir, filePath)
	}

	return res
}

// ActiveLoadsForScope returns fixture loads visible in sc (sc ∪ ancestor scopes ∪ TestMain).
func (fa *FileAnalysis) ActiveLoadsForScope(sc *Scope) []*FixtureLoad {
	if fa == nil {
		return nil
	}
	allowedScopes := make(map[int]bool)
	for cur := sc; cur != nil; {
		allowedScopes[cur.ID] = true
		if cur.ParentID < 0 {
			break
		}
		cur = fa.scopeByID[cur.ParentID]
	}

	var out []*FixtureLoad
	seen := make(map[*FixtureLoad]bool)
	for _, ld := range fa.Loads {
		if allowedScopes[ld.ScopeID] {
			out = append(out, ld)
			seen[ld] = true
		}
	}
	for _, ld := range fa.MainLoads {
		if !seen[ld] {
			out = append(out, ld)
			seen[ld] = true
		}
	}
	return out
}

// ScopeAt returns the innermost enclosing Scope containing (line0, col0).
func (fa *FileAnalysis) ScopeAt(line0, col0 int) *Scope {
	if fa == nil {
		return nil
	}
	var best *Scope
	for _, sc := range fa.Scopes {
		if sc.Range.Contains(line0, col0) {
			if best == nil || rangeSmaller(sc.Range, best.Range) {
				best = sc
			}
		}
	}
	return best
}

// TargetAt identifies what fixture-related element sits at 0-based (line0, col0).
func (fa *FileAnalysis) TargetAt(line0, col0 int) *CursorTarget {
	if fa == nil {
		return nil
	}

	// 1. Direct path argument inside a fixture load call
	for _, ld := range fa.Loads {
		if ld.HelperTrace != nil {
			continue
		}
		for i := range ld.PathArgs {
			pa := &ld.PathArgs[i]
			if pa.Range.Contains(line0, col0) {
				return &CursorTarget{
					Kind:    TargetPathArg,
					Range:   pa.Range,
					Load:    ld,
					PathArg: pa,
					Scope:   fa.scopeByID[ld.ScopeID],
				}
			}
		}
	}

	// 2. Helper call expression
	for _, ld := range fa.Loads {
		if ld.HelperTrace != nil && ld.CallRange.Contains(line0, col0) {
			return &CursorTarget{
				Kind:  TargetHelper,
				Range: ld.CallRange,
				Load:  ld,
				Scope: fa.scopeByID[ld.ScopeID],
			}
		}
	}

	// 3. Direct fixture load call expression (e.g., cursor on `Directory` or `Files`)
	for _, ld := range fa.Loads {
		if ld.HelperTrace == nil && ld.CallRange.Contains(line0, col0) {
			return &CursorTarget{
				Kind:  TargetLoad,
				Range: ld.CallRange,
				Load:  ld,
				Scope: fa.scopeByID[ld.ScopeID],
			}
		}
	}

	// 4. Value literal or bound const/var inside an enclosing scope
	var bestTok *valueToken
	for i := range fa.valueTokens {
		vt := &fa.valueTokens[i]
		if vt.rng.Contains(line0, col0) {
			if bestTok == nil || rangeSmaller(vt.rng, bestTok.rng) {
				bestTok = vt
			}
		}
	}
	if bestTok != nil {
		return &CursorTarget{
			Kind:  TargetValue,
			Range: bestTok.rng,
			Value: bestTok.value,
			Scope: fa.scopeByID[bestTok.scopeID],
		}
	}

	return nil
}

func (a *Analyzer) analyzeBlock(
	res *FileAnalysis,
	fset *token.FileSet,
	fileDir string,
	imports importInfo,
	block *ast.BlockStmt,
	sc *Scope,
	nextScopeID *int,
) {
	if block == nil {
		return
	}
	// First collect local const/var/short-var literal bindings in this block (excluding nested t.Run bodies).
	collectBlockEnv(block, imports, sc.LocalEnv)

	// Track call expressions that are fixture loads so we don't also emit their path strings as value tokens.
	loadCallNodes := make(map[ast.Node]bool)

	for _, stmt := range block.List {
		a.walkStmtInScope(res, fset, fileDir, imports, stmt, sc, nextScopeID, loadCallNodes)
	}
}

func (a *Analyzer) walkStmtInScope(
	res *FileAnalysis,
	fset *token.FileSet,
	fileDir string,
	imports importInfo,
	node ast.Node,
	sc *Scope,
	nextScopeID *int,
	loadCallNodes map[ast.Node]bool,
) {
	if node == nil {
		return
	}
	cfg := a.getConfig()

	ast.Inspect(node, func(n ast.Node) bool {
		if n == nil {
			return false
		}

		// Detect nested t.Run("name", func(t *testing.T) { ... })
		if call, ok := n.(*ast.CallExpr); ok {
			if subName, subBody, isSub := matchTRunCall(call); isSub {
				child := &Scope{
					ID:         *nextScopeID,
					Name:       sc.Name + "/" + subName,
					ParentID:   sc.ID,
					Range:      nodeRange(fset, call),
					Node:       subBody,
					LocalEnv:   cloneMap(sc.LocalEnv),
				}
				*nextScopeID++
				res.Scopes = append(res.Scopes, child)
				res.scopeByID[child.ID] = child
				a.analyzeBlock(res, fset, fileDir, imports, subBody, child, nextScopeID)
				return false
			}

			// Detect direct testfixtures.* or custom_loaders calls
			if kind, multi, argExprs, matched := matchFixtureLoadCall(call, imports, cfg); matched {
				loadCallNodes[call] = true
				var pathArgs []PathArg
				for _, arg := range argExprs {
					if raw, ok := evalStringExpr(arg, imports, sc.LocalEnv); ok && raw != "" {
						pathArgs = append(pathArgs, PathArg{
							RawPath:    raw,
							Range:      nodeRange(fset, arg),
							OriginDir:  fileDir,
							Kind:       kind,
							MultiTable: multi,
						})
					}
				}
				if len(pathArgs) > 0 {
					callRng := nodeRange(fset, call)
					res.Loads = append(res.Loads, &FixtureLoad{
						Kind:       kind,
						MultiTable: multi,
						CallLine:   callRng.Start.Line,
						CallRange:  callRng,
						PathArgs:   pathArgs,
						ScopeID:    sc.ID,
						ScopeName:  sc.Name,
					})
				}
				return false
			}

			// Detect same-module (cross-package or same-package) helper call
			if helperLoads, trace := a.resolveHelperCall(call, fileDir, imports, sc.LocalEnv, 0, map[string]bool{}); len(helperLoads) > 0 {
				loadCallNodes[call] = true
				callRng := nodeRange(fset, call)
				// Ensure every path arg has the helper call range for lookup if needed.
				for i := range helperLoads {
					helperLoads[i].Range = callRng
				}
				if trace != nil && trace.RawTarget == "" {
					trace.RawTarget = helperLoads[0].RawPath
				}
				res.Loads = append(res.Loads, &FixtureLoad{
					Kind:        helperLoads[0].Kind,
					MultiTable:  helperLoads[0].MultiTable,
					CallLine:    callRng.Start.Line,
					CallRange:   callRng,
					PathArgs:    helperLoads,
					HelperTrace: trace,
					ScopeID:     sc.ID,
					ScopeName:   sc.Name,
				})
				return false
			}
		}

		// Collect value tokens (BasicLit, negative numeric UnaryExpr, and bound const/var Ident)
		switch v := n.(type) {
		case *ast.UnaryExpr:
			if v.Op == token.SUB {
				if bl, ok := v.X.(*ast.BasicLit); ok && (bl.Kind == token.INT || bl.Kind == token.FLOAT) {
					res.valueTokens = append(res.valueTokens, valueToken{
						rng:     nodeRange(fset, v),
						value:   "-" + bl.Value,
						scopeID: sc.ID,
					})
					return false
				}
			}
		case *ast.BasicLit:
			if val, ok := basicLitToString(v); ok {
				res.valueTokens = append(res.valueTokens, valueToken{
					rng:     nodeRange(fset, v),
					value:   val,
					scopeID: sc.ID,
				})
			}
			return false
		case *ast.CallExpr:
			// Do not treat callee function identifier as a value token; inspect args only.
			for _, arg := range v.Args {
				a.walkStmtInScope(res, fset, fileDir, imports, arg, sc, nextScopeID, loadCallNodes)
			}
			return false
		case *ast.SelectorExpr:
			// Do not treat package.Ident or struct.Field as local value token unless it's a package-qualified const (future).
			return false
		case *ast.AssignStmt:
			// Only inspect RHS expressions as value tokens so LHS variable names don't shadow/false-trigger.
			for _, rhs := range v.Rhs {
				a.walkStmtInScope(res, fset, fileDir, imports, rhs, sc, nextScopeID, loadCallNodes)
			}
			return false
		case *ast.ValueSpec:
			for _, valExpr := range v.Values {
				a.walkStmtInScope(res, fset, fileDir, imports, valExpr, sc, nextScopeID, loadCallNodes)
			}
			return false
		case *ast.Ident:
			if val, ok := sc.LocalEnv[v.Name]; ok && v.Name != "_" {
				res.valueTokens = append(res.valueTokens, valueToken{
					rng:     nodeRange(fset, v),
					value:   val,
					scopeID: sc.ID,
				})
			}
		}
		return true
	})
}

func (a *Analyzer) resolveHelperCall(
	call *ast.CallExpr,
	callerDir string,
	callerImports importInfo,
	callerEnv map[string]string,
	depth int,
	visited map[string]bool,
) ([]PathArg, *HelperTrace) {
	cfg := a.getConfig()
	nextDepth := depth + 1
	if nextDepth > cfg.MaxHelperDepth {
		return nil, nil
	}

	var targetDir string
	var funcName string
	var displayName string
	var includeTestFiles bool

	switch fun := call.Fun.(type) {
	case *ast.SelectorExpr:
		pkgIdent, ok := fun.X.(*ast.Ident)
		if !ok {
			return nil, nil
		}
		impPath, ok := callerImports.byLocalName[pkgIdent.Name]
		if !ok {
			return nil, nil
		}
		if !a.isSameModuleImport(impPath) {
			return nil, nil
		}
		relPkg := strings.TrimPrefix(impPath, a.modulePath)
		relPkg = strings.TrimPrefix(relPkg, "/")
		targetDir = filepath.Join(a.moduleRoot, filepath.FromSlash(relPkg))
		if !isWithinDir(a.moduleRoot, targetDir) {
			return nil, nil
		}
		funcName = fun.Sel.Name
		displayName = pkgIdent.Name + "." + funcName
		includeTestFiles = false
	case *ast.Ident:
		// Same-package helper call
		if callerDir == "" || !isWithinDir(a.moduleRoot, callerDir) {
			return nil, nil
		}
		targetDir = callerDir
		funcName = fun.Name
		displayName = funcName
		includeTestFiles = true
	default:
		return nil, nil
	}

	visitKey := targetDir + "#" + funcName
	if visited[visitKey] {
		return nil, nil
	}

	fnDecl, fnFset, fnFile, fnFilePath := a.findFuncDeclInDir(targetDir, funcName, includeTestFiles)
	if fnDecl == nil || fnDecl.Body == nil {
		return nil, nil
	}

	visited[visitKey] = true
	defer delete(visited, visitKey)

	helperImports := collectImports(fnFile)
	helperEnv := a.collectPackageEnv(targetDir, fnFilePath, fnFile)
	bindCallArgsToParams(fnDecl, call.Args, callerImports, callerEnv, helperEnv)
	collectBlockEnv(fnDecl.Body, helperImports, helperEnv)

	var found []PathArg
	var firstLoadLine int

	ast.Inspect(fnDecl.Body, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if kind, multi, argExprs, matched := matchFixtureLoadCall(c, helperImports, cfg); matched {
			if firstLoadLine == 0 {
				firstLoadLine = fnFset.Position(c.Pos()).Line
			}
			for _, arg := range argExprs {
				if raw, ok := evalStringExpr(arg, helperImports, helperEnv); ok && raw != "" {
					found = append(found, PathArg{
						RawPath:    raw,
						OriginDir:  targetDir,
						Kind:       kind,
						MultiTable: multi,
					})
				}
			}
			return false
		}
		subArgs, _ := a.resolveHelperCall(c, targetDir, helperImports, helperEnv, nextDepth, visited)
		if len(subArgs) > 0 {
			if firstLoadLine == 0 {
				firstLoadLine = fnFset.Position(c.Pos()).Line
			}
			found = append(found, subArgs...)
			return false
		}
		return true
	})

	if len(found) == 0 {
		return nil, nil
	}

	defLine := firstLoadLine
	if defLine == 0 {
		defLine = fnFset.Position(fnDecl.Pos()).Line
	}
	defRel := filepath.ToSlash(fnFilePath)
	if a.moduleRoot != "" {
		if rel, err := filepath.Rel(a.moduleRoot, fnFilePath); err == nil && !strings.HasPrefix(rel, "..") {
			defRel = filepath.ToSlash(rel)
		}
	}

	trace := &HelperTrace{
		CallName:   displayName,
		DefFile:    fnFilePath,
		DefRelPath: defRel,
		DefLine:    defLine,
		RawTarget:  found[0].RawPath,
	}
	return found, trace
}

func (a *Analyzer) collectSiblingTestMainLoads(dir, currentFile string) []*FixtureLoad {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []*FixtureLoad
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		full := filepath.Join(dir, e.Name())
		if filepath.Clean(full) == filepath.Clean(currentFile) {
			continue
		}
		resolved, ok := a.resolveAllowedGoFile(full, dir)
		if !ok {
			continue
		}
		_, f := a.parseGoFileCached(resolved)
		if f == nil {
			continue
		}
		hasTestMain := false
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if ok && fn.Name != nil && fn.Name.Name == "TestMain" && fn.Body != nil {
				hasTestMain = true
				break
			}
		}
		if !hasTestMain {
			continue
		}
		data, err := readGoFileLimited(resolved, MaxGoFileBytes)
		if err != nil {
			continue
		}
		subRes := a.analyzeFile(resolved, string(data), false)
		for _, ld := range subRes.Loads {
			if sc := subRes.scopeByID[ld.ScopeID]; sc != nil && sc.IsTestMain {
				out = append(out, ld)
			}
		}
	}
	return out
}

func (a *Analyzer) findFuncDeclInDir(dir, funcName string, includeTestFiles bool) (*ast.FuncDecl, *token.FileSet, *ast.File, string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, nil, ""
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		if !includeTestFiles && strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)

	for _, name := range names {
		full := filepath.Join(dir, name)
		fset, f := a.parseGoFileCached(full)
		if f == nil {
			continue
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if ok && fn.Recv == nil && fn.Name != nil && fn.Name.Name == funcName {
				return fn, fset, f, full
			}
		}
	}
	return nil, nil, nil, ""
}

func (a *Analyzer) parseGoFileCached(absPath string) (*token.FileSet, *ast.File) {
	resolved, ok := a.resolveAllowedGoFile(absPath, filepath.Dir(absPath))
	if !ok {
		return nil, nil
	}
	info, err := os.Stat(resolved)
	if err != nil || info.IsDir() || info.Size() > MaxGoFileBytes {
		return nil, nil
	}

	a.mu.RLock()
	if entry, ok := a.goCache[resolved]; ok && entry.modTime.Equal(info.ModTime()) && entry.size == info.Size() {
		a.mu.RUnlock()
		return entry.fset, entry.file
	}
	a.mu.RUnlock()

	data, err := readGoFileLimited(resolved, MaxGoFileBytes)
	if err != nil {
		return nil, nil
	}
	fset := token.NewFileSet()
	file, _ := parser.ParseFile(fset, resolved, data, parser.ParseComments|parser.AllErrors)

	a.mu.Lock()
	if _, exists := a.goCache[resolved]; !exists && len(a.goCache) >= MaxGoCacheEntries {
		evictOldestGoCacheEntry(a.goCache)
	}
	a.seq++
	a.goCache[resolved] = parsedGoCacheEntry{
		seq:     a.seq,
		modTime: info.ModTime(),
		size:    info.Size(),
		fset:    fset,
		file:    file,
	}
	a.mu.Unlock()
	return fset, file
}

func (a *Analyzer) resolveAllowedGoFile(absPath, fallbackRoot string) (string, bool) {
	root := a.moduleRoot
	if root == "" {
		root = fallbackRoot
	}
	if root == "" || absPath == "" {
		return "", false
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", false
	}
	rootResolved, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		return "", false
	}
	targetAbs, err := filepath.Abs(absPath)
	if err != nil {
		return "", false
	}
	targetResolved, err := filepath.EvalSymlinks(targetAbs)
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(rootResolved, targetResolved)
	if err != nil {
		return "", false
	}
	if rel != "." && (rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
		return "", false
	}
	return targetResolved, true
}

func readGoFileLimited(path string, maxBytes int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, os.ErrInvalid
	}
	if info.Size() > maxBytes {
		return nil, io.ErrShortBuffer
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
		return nil, io.ErrShortBuffer
	}
	return data, nil
}

func evictOldestGoCacheEntry(cache map[string]parsedGoCacheEntry) {
	var oldestKey string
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

func (a *Analyzer) collectPackageEnv(dir, currentFile string, currentAST *ast.File) map[string]string {
	env := make(map[string]string)
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
				continue
			}
			full := filepath.Join(dir, e.Name())
			if filepath.Clean(full) == filepath.Clean(currentFile) {
				continue
			}
			_, f := a.parseGoFileCached(full)
			if f != nil {
				collectFileTopLevelEnv(f, collectImports(f), env)
			}
		}
	}
	if currentAST != nil {
		collectFileTopLevelEnv(currentAST, collectImports(currentAST), env)
	}
	return env
}

func (a *Analyzer) isSameModuleImport(impPath string) bool {
	if a.moduleRoot == "" || a.modulePath == "" || impPath == "" {
		return false
	}
	return impPath == a.modulePath || strings.HasPrefix(impPath, a.modulePath+"/")
}

type importInfo struct {
	testfixturesAliases map[string]bool
	filepathAliases     map[string]bool
	pathAliases         map[string]bool
	byLocalName         map[string]string
}

func collectImports(f *ast.File) importInfo {
	info := importInfo{
		testfixturesAliases: make(map[string]bool),
		filepathAliases:     make(map[string]bool),
		pathAliases:         make(map[string]bool),
		byLocalName:         make(map[string]string),
	}
	if f == nil {
		return info
	}
	for _, imp := range f.Imports {
		if imp == nil || imp.Path == nil {
			continue
		}
		impPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		localName := ""
		if imp.Name != nil && imp.Name.Name != "" {
			localName = imp.Name.Name
		} else {
			localName = defaultImportLocalName(impPath)
		}
		if localName == "_" || localName == "." || localName == "" {
			continue
		}
		info.byLocalName[localName] = impPath

		if isTestfixturesImport(impPath) {
			info.testfixturesAliases[localName] = true
		}
		if impPath == "path/filepath" {
			info.filepathAliases[localName] = true
		}
		if impPath == "path" {
			info.pathAliases[localName] = true
		}
	}
	return info
}

func isTestfixturesImport(impPath string) bool {
	return impPath == "github.com/go-testfixtures/testfixtures" ||
		strings.HasPrefix(impPath, "github.com/go-testfixtures/testfixtures/")
}

func defaultImportLocalName(impPath string) string {
	if isTestfixturesImport(impPath) {
		return "testfixtures"
	}
	base := path.Base(impPath)
	// Handle Go module major version suffix like .../v2, .../v3
	if len(base) >= 2 && base[0] == 'v' {
		if _, err := strconv.Atoi(base[1:]); err == nil {
			parent := path.Base(path.Dir(impPath))
			if parent != "." && parent != "/" {
				return parent
			}
		}
	}
	return base
}

func matchTRunCall(call *ast.CallExpr) (string, *ast.BlockStmt, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel == nil || sel.Sel.Name != "Run" || len(call.Args) < 2 {
		return "", nil, false
	}
	fnLit, ok := call.Args[1].(*ast.FuncLit)
	if !ok || fnLit.Body == nil {
		return "", nil, false
	}
	name := "subtest"
	if bl, ok := call.Args[0].(*ast.BasicLit); ok {
		if s, err := strconv.Unquote(bl.Value); err == nil {
			name = s
		}
	}
	return name, fnLit.Body, true
}

func matchFixtureLoadCall(call *ast.CallExpr, imports importInfo, cfg *config.Config) (LoadKind, bool, []ast.Expr, bool) {
	// 1. Standard testfixtures.* APIs
	if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
		if pkgIdent, ok := sel.X.(*ast.Ident); ok && imports.testfixturesAliases[pkgIdent.Name] {
			switch sel.Sel.Name {
			case "Directory":
				return LoadDirectory, false, call.Args, true
			case "Files":
				return LoadFiles, false, call.Args, true
			case "Paths":
				return LoadPaths, false, call.Args, true
			case "FilesMultiTables":
				return LoadFilesMultiTables, true, call.Args, true
			}
		}
	}

	// 2. Custom loaders from .fixture-lens.yaml
	if cfg != nil && len(cfg.CustomLoaders) > 0 {
		callName, shortName := callDisplayNames(call.Fun)
		for _, cl := range cfg.CustomLoaders {
			if cl.Name == "" {
				continue
			}
			if cl.Name == callName || cl.Name == shortName {
				args := selectArgsByIndices(call.Args, cl.ArgIndices)
				return LoadCustom, cl.MultiTable, args, true
			}
		}
	}

	return "", false, nil, false
}

func callDisplayNames(fun ast.Expr) (full string, short string) {
	switch f := fun.(type) {
	case *ast.Ident:
		return f.Name, f.Name
	case *ast.SelectorExpr:
		if id, ok := f.X.(*ast.Ident); ok {
			return id.Name + "." + f.Sel.Name, f.Sel.Name
		}
		return f.Sel.Name, f.Sel.Name
	default:
		return "", ""
	}
}

func selectArgsByIndices(args []ast.Expr, indices []int) []ast.Expr {
	if len(indices) == 0 {
		return args
	}
	var out []ast.Expr
	for _, idx := range indices {
		if idx >= 0 && idx < len(args) {
			out = append(out, args[idx])
		}
	}
	return out
}

func collectFileTopLevelEnv(f *ast.File, imports importInfo, env map[string]string) {
	if f == nil {
		return
	}
	// Fixed-point pass (bounded) handles constants/vars declared in any order.
	for pass := 0; pass < 4; pass++ {
		changed := false
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || (gd.Tok != token.CONST && gd.Tok != token.VAR) {
				continue
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, name := range vs.Names {
					if name == nil || name.Name == "_" || i >= len(vs.Values) {
						continue
					}
					if val, ok := evalLiteralExpr(vs.Values[i], imports, env); ok {
						if prev, exists := env[name.Name]; !exists || prev != val {
							env[name.Name] = val
							changed = true
						}
					}
				}
			}
		}
		if !changed {
			break
		}
	}
}

func collectBlockEnv(block *ast.BlockStmt, imports importInfo, env map[string]string) {
	if block == nil {
		return
	}
	for _, stmt := range block.List {
		switch s := stmt.(type) {
		case *ast.DeclStmt:
			if gd, ok := s.Decl.(*ast.GenDecl); ok && (gd.Tok == token.CONST || gd.Tok == token.VAR) {
				for _, spec := range gd.Specs {
					if vs, ok := spec.(*ast.ValueSpec); ok {
						for i, name := range vs.Names {
							if name != nil && name.Name != "_" && i < len(vs.Values) {
								if val, ok := evalLiteralExpr(vs.Values[i], imports, env); ok {
									env[name.Name] = val
								}
							}
						}
					}
				}
			}
		case *ast.AssignStmt:
			if len(s.Lhs) == len(s.Rhs) {
				for i := range s.Lhs {
					if id, ok := s.Lhs[i].(*ast.Ident); ok && id.Name != "_" {
						if val, ok := evalLiteralExpr(s.Rhs[i], imports, env); ok {
							env[id.Name] = val
						}
					}
				}
			}
		}
	}
}

func bindCallArgsToParams(fn *ast.FuncDecl, args []ast.Expr, callerImports importInfo, callerEnv, helperEnv map[string]string) {
	if fn.Type == nil || fn.Type.Params == nil {
		return
	}
	var paramNames []string
	for _, field := range fn.Type.Params.List {
		if len(field.Names) == 0 {
			paramNames = append(paramNames, "")
			continue
		}
		for _, n := range field.Names {
			paramNames = append(paramNames, n.Name)
		}
	}
	for i, name := range paramNames {
		if name == "" || name == "_" || i >= len(args) {
			continue
		}
		if val, ok := evalLiteralExpr(args[i], callerImports, callerEnv); ok {
			helperEnv[name] = val
		}
	}
}

func evalStringExpr(expr ast.Expr, imports importInfo, env map[string]string) (string, bool) {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind == token.STRING {
			s, err := strconv.Unquote(e.Value)
			return s, err == nil
		}
	case *ast.Ident:
		val, ok := env[e.Name]
		return val, ok
	case *ast.BinaryExpr:
		if e.Op == token.ADD {
			l, ok1 := evalStringExpr(e.X, imports, env)
			r, ok2 := evalStringExpr(e.Y, imports, env)
			if ok1 && ok2 {
				return l + r, true
			}
		}
	case *ast.CallExpr:
		if sel, ok := e.Fun.(*ast.SelectorExpr); ok {
			if pkgIdent, ok := sel.X.(*ast.Ident); ok && sel.Sel.Name == "Join" {
				if imports.filepathAliases[pkgIdent.Name] || imports.pathAliases[pkgIdent.Name] {
					parts := make([]string, 0, len(e.Args))
					for _, arg := range e.Args {
						part, ok := evalStringExpr(arg, imports, env)
						if !ok {
							return "", false
						}
						parts = append(parts, part)
					}
					return filepath.ToSlash(filepath.Join(parts...)), true
				}
			}
		}
	case *ast.ParenExpr:
		return evalStringExpr(e.X, imports, env)
	}
	return "", false
}

func evalLiteralExpr(expr ast.Expr, imports importInfo, env map[string]string) (string, bool) {
	if s, ok := evalStringExpr(expr, imports, env); ok {
		return s, true
	}
	switch e := expr.(type) {
	case *ast.BasicLit:
		return basicLitToString(e)
	case *ast.UnaryExpr:
		if e.Op == token.SUB {
			if bl, ok := e.X.(*ast.BasicLit); ok && (bl.Kind == token.INT || bl.Kind == token.FLOAT) {
				return "-" + bl.Value, true
			}
		}
	case *ast.ParenExpr:
		return evalLiteralExpr(e.X, imports, env)
	}
	return "", false
}

func basicLitToString(bl *ast.BasicLit) (string, bool) {
	if bl == nil {
		return "", false
	}
	switch bl.Kind {
	case token.STRING, token.CHAR:
		s, err := strconv.Unquote(bl.Value)
		if err != nil {
			return "", false
		}
		return s, true
	case token.INT, token.FLOAT:
		return bl.Value, true
	default:
		return "", false
	}
}

func nodeRange(fset *token.FileSet, n ast.Node) Range {
	start := fset.Position(n.Pos())
	end := fset.Position(n.End())
	return Range{
		Start: Position{Line: max(0, start.Line-1), Col: max(0, start.Column-1)},
		End:   Position{Line: max(0, end.Line-1), Col: max(0, end.Column-1)},
	}
}

func rangeSmaller(a, b Range) bool {
	aLines := a.End.Line - a.Start.Line
	bLines := b.End.Line - b.Start.Line
	if aLines != bLines {
		return aLines < bLines
	}
	return (a.End.Col - a.Start.Col) < (b.End.Col - b.Start.Col)
}

func cloneMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func isWithinDir(root, target string) bool {
	if root == "" || target == "" {
		return false
	}
	r, err1 := filepath.Abs(root)
	t, err2 := filepath.Abs(target)
	if err1 != nil || err2 != nil {
		return false
	}
	rr, err := filepath.EvalSymlinks(r)
	if err != nil {
		return false
	}
	rt, err := filepath.EvalSymlinks(t)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(rr, rt)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}
