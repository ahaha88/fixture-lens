package render

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/fixture-lens/fixture-lens/internal/analyzer"
	"github.com/fixture-lens/fixture-lens/internal/config"
	"github.com/fixture-lens/fixture-lens/internal/relations"
	"github.com/fixture-lens/fixture-lens/internal/yamlidx"
)

const maxCellRunes = 64

type ValueMatch struct {
	Table      *yamlidx.Table           `json:"table"`
	Row        yamlidx.Row              `json:"row"`
	Column     string                   `json:"column"`
	Value      string                   `json:"value"`
	ScopeName  string                   `json:"scope"`
	Related    []relations.RelatedGroup `json:"related,omitempty"`
}

// NormalizeCell applies ui-contract.md §2.3 normalization & escaping rules:
// null -> _null_, newlines -> space, >64 runes -> 64 runes + '…', '|' -> '\|', '`' -> '\`'.
func NormalizeCell(v yamlidx.ColumnValue) string {
	if v.IsNull {
		return "_null_"
	}
	s := v.Raw
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	if utf8.RuneCountInString(s) > maxCellRunes {
		runes := []rune(s)
		s = string(runes[:maxCellRunes]) + "…"
	}
	s = strings.ReplaceAll(s, "|", `\|`)
	s = strings.ReplaceAll(s, "`", "\\`")
	return s
}

// PathHover formats UI-001 (and UI-005 warning callouts) Markdown for a fixture path or helper call.
func PathHover(trace *analyzer.HelperTrace, tables []*yamlidx.Table, skipped []yamlidx.SkippedFile, cfg *config.Config) string {
	if cfg == nil {
		cfg = config.Default()
	}

	sorted := append([]*yamlidx.Table(nil), tables...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Name != sorted[j].Name {
			return sorted[i].Name < sorted[j].Name
		}
		return sorted[i].RelPath < sorted[j].RelPath
	})

	var parts []string
	var b strings.Builder

	if trace != nil {
		fmt.Fprintf(&b, "_Resolved via helper `%s` (`%s:L%d`) → `%s`_\n\n",
			SanitizeInlineCode(trace.CallName),
			SanitizeInlineCode(trace.DefRelPath),
			trace.DefLine,
			SanitizeInlineCode(trace.RawTarget))
	}

	for _, tbl := range sorted {
		parts = append(parts, renderFixtureTableSection(tbl, cfg))
	}

	b.WriteString(strings.Join(parts, "\n\n---\n\n"))

	if len(skipped) > 0 {
		if len(parts) > 0 {
			b.WriteString("\n\n")
		}
		for i, sk := range skipped {
			if i > 0 {
				b.WriteString("\n")
			}
			b.WriteString(FormatWarningCallout(sk))
		}
	}

	return strings.TrimSpace(b.String())
}

// ValueHover formats UI-002 Markdown for matched fixture rows and FK-expanded related records.
func ValueHover(matches []ValueMatch, cfg *config.Config) string {
	if len(matches) == 0 {
		return ""
	}
	if cfg == nil {
		cfg = config.Default()
	}

	var sections []string
	for _, m := range matches {
		var b strings.Builder
		fmt.Fprintf(&b, "### Match: `%s` (`%s` = `%s`, L%d)\n",
			SanitizeInlineCode(m.Table.Name),
			SanitizeInlineCode(m.Column),
			SanitizeInlineCode(m.Value),
			m.Row.Line)
		if m.ScopeName != "" {
			fmt.Fprintf(&b, "_File: `%s` (scope: `%s`)_\n\n",
				SanitizeInlineCode(m.Table.RelPath),
				SanitizeInlineCode(m.ScopeName))
		} else {
			fmt.Fprintf(&b, "_File: `%s`_\n\n", SanitizeInlineCode(m.Table.RelPath))
		}

		visCols, _ := visibleColumns(m.Table.Columns, cfg)
		writeGFMTable(&b, visCols, []yamlidx.Row{m.Row})

		for _, rel := range m.Related {
			fmt.Fprintf(&b, "\n\n#### Related: `%s` ← `%s.%s → %s.%s` [%s] (%s)\n",
				SanitizeInlineCode(rel.TargetTable.Name),
				SanitizeInlineCode(rel.FromTable), SanitizeInlineCode(rel.FromColumn),
				SanitizeInlineCode(rel.ToTable), SanitizeInlineCode(rel.ToColumn),
				sanitizePlainText(rel.SourceLabel),
				rowCountLabel(len(rel.Rows)),
			)
			fmt.Fprintf(&b, "_File: `%s`_\n\n", SanitizeInlineCode(rel.TargetTable.RelPath))

			relVisCols, _ := visibleColumns(rel.TargetTable.Columns, cfg)
			shown := rel.Rows
			remaining := 0
			if cfg.MaxRows > 0 && len(shown) > cfg.MaxRows {
				remaining = len(shown) - cfg.MaxRows
				shown = shown[:cfg.MaxRows]
			}
			writeGFMTable(&b, relVisCols, shown)
			if remaining > 0 {
				fmt.Fprintf(&b, "\n\n... (+%d more rows)", remaining)
			}
		}

		sections = append(sections, strings.TrimSpace(b.String()))
	}

	return strings.Join(sections, "\n\n---\n\n")
}

// FormatWarningCallout formats UI-005 callouts for blocked or skipped files.
func FormatWarningCallout(sk yamlidx.SkippedFile) string {
	if sk.Blocked {
		target := sk.RawPath
		if target == "" {
			target = sk.RelPath
		}
		return fmt.Sprintf("> ⚠️ Blocked path `%s`: outside workspace/module boundary (NFR-003)", SanitizeInlineCode(target))
	}
	target := sk.RelPath
	if target == "" {
		target = sk.RawPath
	}
	return fmt.Sprintf("> ⚠️ Skipped `%s`: %s", SanitizeInlineCode(target), sanitizePlainText(sk.Reason))
}

// FormatInlayHint formats the end-of-line summary per ui-contract.md §3.
// Returns "" when there are no non-empty tables to display.
func FormatInlayHint(tables []*yamlidx.Table, hasSkipped bool) string {
	type item struct {
		name string
		rows int
	}
	var items []item
	for _, t := range tables {
		if t == nil || len(t.Rows) == 0 {
			continue
		}
		items = append(items, item{name: flattenNewlines(t.Name), rows: len(t.Rows)})
	}
	if len(items) == 0 {
		return ""
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].name < items[j].name
	})

	const maxInline = 4
	var parts []string
	limit := len(items)
	extra := 0
	if len(items) >= 5 {
		limit = maxInline
		extra = len(items) - maxInline
	}
	for i := 0; i < limit; i++ {
		parts = append(parts, fmt.Sprintf("%s(%d)", items[i].name, items[i].rows))
	}
	label := strings.Join(parts, ", ")
	if extra > 0 {
		label += fmt.Sprintf(", +%d tables", extra)
	}
	if hasSkipped {
		label += " ⚠"
	}
	return label
}

func renderFixtureTableSection(tbl *yamlidx.Table, cfg *config.Config) string {
	var b strings.Builder
	visCols, hiddenPresent := visibleColumns(tbl.Columns, cfg)

	fmt.Fprintf(&b, "### Fixture: `%s` (%s)\n", SanitizeInlineCode(tbl.Name), rowCountLabel(len(tbl.Rows)))
	if len(hiddenPresent) > 0 {
		quoted := make([]string, len(hiddenPresent))
		for i, h := range hiddenPresent {
			quoted[i] = "`" + SanitizeInlineCode(h) + "`"
		}
		fmt.Fprintf(&b, "_File: `%s` — hidden: %s_\n\n", SanitizeInlineCode(tbl.RelPath), strings.Join(quoted, ", "))
	} else {
		fmt.Fprintf(&b, "_File: `%s`_\n\n", SanitizeInlineCode(tbl.RelPath))
	}

	if len(tbl.Rows) == 0 {
		b.WriteString("_0 rows (empty fixture)_")
		return b.String()
	}

	shown := tbl.Rows
	remaining := 0
	if cfg.MaxRows > 0 && len(shown) > cfg.MaxRows {
		remaining = len(shown) - cfg.MaxRows
		shown = shown[:cfg.MaxRows]
	}

	writeGFMTable(&b, visCols, shown)
	if remaining > 0 {
		fmt.Fprintf(&b, "\n\n... (+%d more rows)", remaining)
	}
	return b.String()
}

func visibleColumns(cols []string, cfg *config.Config) (visible []string, hiddenPresent []string) {
	for _, c := range cols {
		if cfg != nil && cfg.IsHiddenColumn(c) {
			hiddenPresent = append(hiddenPresent, c)
			continue
		}
		visible = append(visible, c)
	}
	return visible, hiddenPresent
}

func writeGFMTable(b *strings.Builder, cols []string, rows []yamlidx.Row) {
	headers := make([]string, 0, len(cols)+1)
	headers = append(headers, "line")
	for _, col := range cols {
		headers = append(headers, SanitizeTableCell(col))
	}

	b.WriteString("| " + strings.Join(headers, " | ") + " |\n")
	seps := make([]string, len(headers))
	for i := range seps {
		seps[i] = ":---"
	}
	b.WriteString("| " + strings.Join(seps, " | ") + " |")

	for _, r := range rows {
		cells := make([]string, 0, len(headers))
		cells = append(cells, fmt.Sprintf("L%d", r.Line))
		for _, col := range cols {
			val, ok := r.Values[col]
			if !ok {
				cells = append(cells, "_null_")
			} else {
				cells = append(cells, NormalizeCell(val))
			}
		}
		b.WriteString("\n| " + strings.Join(cells, " | ") + " |")
	}
}

func rowCountLabel(n int) string {
	if n == 1 {
		return "1 row"
	}
	return fmt.Sprintf("%d rows", n)
}

func flattenNewlines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return s
}

// SanitizeInlineCode normalizes newlines to spaces and escapes backticks inside Markdown inline code spans.
func SanitizeInlineCode(s string) string {
	s = flattenNewlines(s)
	return strings.ReplaceAll(s, "`", "\\`")
}

// SanitizeTableCell normalizes newlines and escapes pipes and backticks inside GFM Markdown table cells/headers.
func SanitizeTableCell(s string) string {
	s = flattenNewlines(s)
	s = strings.ReplaceAll(s, "|", `\|`)
	return strings.ReplaceAll(s, "`", "\\`")
}

func sanitizePlainText(s string) string {
	s = flattenNewlines(s)
	return strings.ReplaceAll(s, "`", "\\`")
}
