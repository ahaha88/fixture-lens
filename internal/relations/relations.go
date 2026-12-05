package relations

import (
	"fmt"
	"sort"
	"strings"

	"github.com/fixture-lens/fixture-lens/internal/config"
	"github.com/fixture-lens/fixture-lens/internal/yamlidx"
)

type RelatedGroup struct {
	TargetTable *yamlidx.Table `json:"target_table"`
	FromTable   string         `json:"from_table"`
	FromColumn  string         `json:"from_column"`
	ToTable     string         `json:"to_table"`
	ToColumn    string         `json:"to_column"`
	Explicit    bool           `json:"explicit"`
	SourceLabel string         `json:"source_label"`
	Rows        []yamlidx.Row  `json:"rows"`
}

type edgeDef struct {
	fromTable  string
	fromColumn string
	toTable    string
	toColumn   string
	explicit   bool
}

type rowKey struct {
	table string
	file  string
	line  int
}

type seedItem struct {
	table *yamlidx.Table
	row   yamlidx.Row
	depth int
}

// Resolve expands FK-related records for a matched primary row up to maxDepth hops.
// Explicit relations from .fixture-lens.yaml always take priority and appear before convention relations.
func Resolve(
	primaryTable *yamlidx.Table,
	primaryRow yamlidx.Row,
	scopeTables []*yamlidx.Table,
	explicit []config.RelationConfig,
	maxDepth int,
) []RelatedGroup {
	if primaryTable == nil || maxDepth <= 0 || len(scopeTables) == 0 {
		return nil
	}

	tablesByName := make(map[string][]*yamlidx.Table)
	for _, t := range scopeTables {
		if t != nil {
			tablesByName[t.Name] = append(tablesByName[t.Name], t)
		}
	}

	edges := buildEdges(scopeTables, explicit)
	if len(edges) == 0 {
		return nil
	}

	visited := map[rowKey]bool{
		{table: primaryTable.Name, file: primaryTable.FilePath, line: primaryRow.Line}: true,
	}

	type groupKey struct {
		targetTable string
		targetFile  string
		fromTable   string
		fromCol     string
		toTable     string
		toCol       string
		explicit    bool
	}

	groupMap := make(map[groupKey]*RelatedGroup)
	var groupOrder []groupKey

	queue := []seedItem{{table: primaryTable, row: primaryRow, depth: 0}}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur.depth >= maxDepth {
			continue
		}

		for _, edge := range edges {
			// Reverse direction (parent -> child): current is ToTable, look up FromTable where FromColumn == current.ToColumn
			if cur.table.Name == edge.toTable {
				val, ok := cur.row.Values[edge.toColumn]
				if ok && !val.IsNull && val.Raw != "" {
					for _, candTbl := range tablesByName[edge.fromTable] {
						matched := findMatchingRows(candTbl, edge.fromColumn, val.Raw, visited)
						if len(matched) == 0 {
							continue
						}
						gk := groupKey{
							targetTable: candTbl.Name,
							targetFile:  candTbl.FilePath,
							fromTable:   edge.fromTable,
							fromCol:     edge.fromColumn,
							toTable:     edge.toTable,
							toCol:       edge.toColumn,
							explicit:    edge.explicit,
						}
						g := ensureGroup(groupMap, &groupOrder, gk, candTbl, edge)
						for _, mr := range matched {
							visited[rowKey{table: candTbl.Name, file: candTbl.FilePath, line: mr.Line}] = true
							g.Rows = append(g.Rows, mr)
							if cur.depth+1 < maxDepth {
								queue = append(queue, seedItem{table: candTbl, row: mr, depth: cur.depth + 1})
							}
						}
					}
				}
			}

			// Forward direction (child -> parent): current is FromTable, look up ToTable where ToColumn == current.FromColumn
			if cur.table.Name == edge.fromTable {
				val, ok := cur.row.Values[edge.fromColumn]
				if ok && !val.IsNull && val.Raw != "" {
					for _, candTbl := range tablesByName[edge.toTable] {
						matched := findMatchingRows(candTbl, edge.toColumn, val.Raw, visited)
						if len(matched) == 0 {
							continue
						}
						gk := groupKey{
							targetTable: candTbl.Name,
							targetFile:  candTbl.FilePath,
							fromTable:   edge.fromTable,
							fromCol:     edge.fromColumn,
							toTable:     edge.toTable,
							toCol:       edge.toColumn,
							explicit:    edge.explicit,
						}
						g := ensureGroup(groupMap, &groupOrder, gk, candTbl, edge)
						for _, mr := range matched {
							visited[rowKey{table: candTbl.Name, file: candTbl.FilePath, line: mr.Line}] = true
							g.Rows = append(g.Rows, mr)
							if cur.depth+1 < maxDepth {
								queue = append(queue, seedItem{table: candTbl, row: mr, depth: cur.depth + 1})
							}
						}
					}
				}
			}
		}
	}

	var explicitGroups []RelatedGroup
	var conventionGroups []RelatedGroup
	for _, gk := range groupOrder {
		g := groupMap[gk]
		if g == nil || len(g.Rows) == 0 {
			continue
		}
		if g.Explicit {
			explicitGroups = append(explicitGroups, *g)
		} else {
			conventionGroups = append(conventionGroups, *g)
		}
	}

	sort.SliceStable(conventionGroups, func(i, j int) bool {
		if conventionGroups[i].TargetTable.Name != conventionGroups[j].TargetTable.Name {
			return conventionGroups[i].TargetTable.Name < conventionGroups[j].TargetTable.Name
		}
		return conventionGroups[i].FromColumn < conventionGroups[j].FromColumn
	})

	return append(explicitGroups, conventionGroups...)
}

func ensureGroup[K comparable](m map[K]*RelatedGroup, order *[]K, key K, target *yamlidx.Table, edge edgeDef) *RelatedGroup {
	if g, ok := m[key]; ok {
		return g
	}
	srcLabel := "convention"
	if edge.explicit {
		srcLabel = "explicit (.fixture-lens.yaml)"
	}
	g := &RelatedGroup{
		TargetTable: target,
		FromTable:   edge.fromTable,
		FromColumn:  edge.fromColumn,
		ToTable:     edge.toTable,
		ToColumn:    edge.toColumn,
		Explicit:    edge.explicit,
		SourceLabel: srcLabel,
	}
	m[key] = g
	*order = append(*order, key)
	return g
}

func findMatchingRows(tbl *yamlidx.Table, col, want string, visited map[rowKey]bool) []yamlidx.Row {
	var out []yamlidx.Row
	for _, r := range tbl.Rows {
		if visited[rowKey{table: tbl.Name, file: tbl.FilePath, line: r.Line}] {
			continue
		}
		v, ok := r.Values[col]
		if ok && !v.IsNull && v.Raw == want {
			out = append(out, r)
		}
	}
	return out
}

func buildEdges(scopeTables []*yamlidx.Table, explicit []config.RelationConfig) []edgeDef {
	var edges []edgeDef
	seen := make(map[string]bool)

	addEdge := func(e edgeDef) {
		key := fmt.Sprintf("%s.%s->%s.%s", e.fromTable, e.fromColumn, e.toTable, e.toColumn)
		if seen[key] {
			return
		}
		seen[key] = true
		edges = append(edges, e)
	}

	// 1. Explicit relations first
	for _, rel := range explicit {
		if rel.FromTable == "" || rel.FromColumn == "" || rel.ToTable == "" || rel.ToColumn == "" {
			continue
		}
		addEdge(edgeDef{
			fromTable:  rel.FromTable,
			fromColumn: rel.FromColumn,
			toTable:    rel.ToTable,
			toColumn:   rel.ToColumn,
			explicit:   true,
		})
	}

	// 2. Convention relations: <singular(parent)>_id -> <parent>.id
	parentByFK := make(map[string]string)
	for _, t := range scopeTables {
		if t == nil || !tableHasColumn(t, "id") {
			continue
		}
		for _, singular := range singularCandidates(t.Name) {
			fkCol := singular + "_id"
			if _, exists := parentByFK[fkCol]; !exists {
				parentByFK[fkCol] = t.Name
			}
		}
	}

	var convEdges []edgeDef
	for _, child := range scopeTables {
		if child == nil {
			continue
		}
		for _, col := range child.Columns {
			if !strings.HasSuffix(col, "_id") {
				continue
			}
			parentName, ok := parentByFK[col]
			if !ok || parentName == child.Name {
				continue
			}
			convEdges = append(convEdges, edgeDef{
				fromTable:  child.Name,
				fromColumn: col,
				toTable:    parentName,
				toColumn:   "id",
				explicit:   false,
			})
		}
	}

	sort.Slice(convEdges, func(i, j int) bool {
		if convEdges[i].fromTable != convEdges[j].fromTable {
			return convEdges[i].fromTable < convEdges[j].fromTable
		}
		if convEdges[i].fromColumn != convEdges[j].fromColumn {
			return convEdges[i].fromColumn < convEdges[j].fromColumn
		}
		return convEdges[i].toTable < convEdges[j].toTable
	})
	for _, e := range convEdges {
		addEdge(e)
	}

	return edges
}

func tableHasColumn(t *yamlidx.Table, col string) bool {
	for _, c := range t.Columns {
		if c == col {
			return true
		}
	}
	return false
}

func singularCandidates(tableName string) []string {
	var out []string
	add := func(s string) {
		if s == "" {
			return
		}
		for _, existing := range out {
			if existing == s {
				return
			}
		}
		out = append(out, s)
	}

	lower := strings.ToLower(tableName)
	switch {
	case strings.HasSuffix(lower, "ies") && len(lower) > 3:
		add(tableName[:len(tableName)-3] + "y")
	case strings.HasSuffix(lower, "ches") || strings.HasSuffix(lower, "shes") ||
		strings.HasSuffix(lower, "xes") || strings.HasSuffix(lower, "zes") || strings.HasSuffix(lower, "ses"):
		if len(tableName) > 2 {
			add(tableName[:len(tableName)-2])
		}
	case strings.HasSuffix(lower, "s") && !strings.HasSuffix(lower, "ss") && !strings.HasSuffix(lower, "us") && !strings.HasSuffix(lower, "is"):
		if len(tableName) > 1 {
			add(tableName[:len(tableName)-1])
		}
	}
	add(tableName)
	return out
}
