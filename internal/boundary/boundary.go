package boundary

import (
	"os"
	"path/filepath"
	"strings"
)

// Guard enforces workspace / Go module / base_dir path boundary checks (NFR-003).
type Guard struct {
	roots []string
}

// New constructs a Guard allowing paths under any non-empty root among workspaceRoot, moduleRoot, and baseDir.
func New(workspaceRoot, moduleRoot, baseDir string) *Guard {
	g := &Guard{}
	seen := make(map[string]struct{})
	addRoot := func(r string) {
		if r == "" {
			return
		}
		norm := normalizePath(r)
		if norm == "" {
			return
		}
		if _, exists := seen[norm]; !exists {
			seen[norm] = struct{}{}
			g.roots = append(g.roots, norm)
		}
	}
	addRoot(workspaceRoot)
	addRoot(moduleRoot)
	if baseDir != "" {
		if !filepath.IsAbs(baseDir) {
			anchor := workspaceRoot
			if anchor == "" {
				anchor = moduleRoot
			}
			if anchor != "" {
				baseDir = filepath.Join(anchor, baseDir)
			}
		}
		addRoot(baseDir)
	}
	return g
}

// IsWithin checks whether candidate resolves inside at least one allowed root.
// It resolves symlinks along existing path prefixes so symlink escapes are blocked.
func (g *Guard) IsWithin(candidate string) bool {
	if g == nil || len(g.roots) == 0 || candidate == "" {
		return false
	}
	resolved := resolvePathWithSymlinks(candidate)
	if resolved == "" {
		return false
	}
	for _, root := range g.roots {
		if isSubPath(root, resolved) {
			return true
		}
	}
	return false
}

// Resolve resolves rawPath against searchBases while strictly enforcing path boundaries.
// Returns (resolvedAbsPath, allowed, found).
// If the path escapes the allowed boundary, allowed is false and the file is never read or stat'd.
func (g *Guard) Resolve(rawPath string, searchBases []string) (string, bool, bool) {
	if rawPath == "" {
		return "", true, false
	}

	if filepath.IsAbs(rawPath) {
		if !g.IsWithin(rawPath) {
			return "", false, false
		}
		resolved := resolvePathWithSymlinks(rawPath)
		if _, err := os.Stat(resolved); err == nil {
			if !g.IsWithin(resolved) {
				return "", false, false
			}
			return resolved, true, true
		}
		return "", true, false
	}

	if len(searchBases) == 0 {
		return "", false, false
	}

	// Primary base (caller directory): if rawPath escapes boundary from primary base,
	// reject immediately without trying fallback bases.
	primaryCand := filepath.Join(searchBases[0], filepath.FromSlash(rawPath))
	if !g.IsWithin(primaryCand) {
		return "", false, false
	}

	seenBase := make(map[string]struct{}, len(searchBases))
	for _, base := range searchBases {
		if base == "" {
			continue
		}
		normBase := normalizePath(base)
		if _, ok := seenBase[normBase]; ok {
			continue
		}
		seenBase[normBase] = struct{}{}

		cand := filepath.Join(normBase, filepath.FromSlash(rawPath))
		if !g.IsWithin(cand) {
			continue
		}
		resolved := resolvePathWithSymlinks(cand)
		if !g.IsWithin(resolved) {
			return "", false, false
		}
		if _, err := os.Stat(resolved); err == nil {
			return resolved, true, true
		}
	}

	return "", true, false
}

func isSubPath(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func normalizePath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	return resolvePathWithSymlinks(abs)
}

// resolvePathWithSymlinks resolves symlinks for the deepest existing ancestor of p
// and appends any remaining non-existent path components cleanly.
func resolvePathWithSymlinks(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return ""
	}
	abs = filepath.Clean(abs)
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved)
	}

	// Walk upward until an existing ancestor is found.
	var tail []string
	cur := abs
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			parts := make([]string, 0, len(tail)+1)
			parts = append(parts, resolved)
			for i := len(tail) - 1; i >= 0; i-- {
				parts = append(parts, tail[i])
			}
			return filepath.Clean(filepath.Join(parts...))
		}
	}
	return abs
}
