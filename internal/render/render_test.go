package render_test

import (
	"strings"
	"testing"

	"github.com/fixture-lens/fixture-lens/internal/analyzer"
	"github.com/fixture-lens/fixture-lens/internal/config"
	"github.com/fixture-lens/fixture-lens/internal/render"
	"github.com/fixture-lens/fixture-lens/internal/yamlidx"
)

func TestNormalizeCell(t *testing.T) {
	if got := render.NormalizeCell(yamlidx.ColumnValue{IsNull: true}); got != "_null_" {
		t.Errorf("null cell = %q, want _null_", got)
	}
	if got := render.NormalizeCell(yamlidx.ColumnValue{Raw: "Alpha | Beta"}); got != `Alpha \| Beta` {
		t.Errorf("pipe cell = %q", got)
	}
	if got := render.NormalizeCell(yamlidx.ColumnValue{Raw: "a\nb\r\nc"}); got != "a b c" {
		t.Errorf("newline cell = %q", got)
	}
	if got := render.NormalizeCell(yamlidx.ColumnValue{Raw: "use `cmd`"}); got != "use \\`cmd\\`" {
		t.Errorf("backtick cell = %q", got)
	}
	long := strings.Repeat("x", 70)
	want := strings.Repeat("x", 64) + "…"
	if got := render.NormalizeCell(yamlidx.ColumnValue{Raw: long}); got != want {
		t.Errorf("long cell = %q, want %q", got, want)
	}
}

func TestFormatInlayHint(t *testing.T) {
	tables := []*yamlidx.Table{
		{Name: "users", Rows: make([]yamlidx.Row, 5)},
		{Name: "scores", Rows: make([]yamlidx.Row, 6)},
		{Name: "orders", Rows: make([]yamlidx.Row, 3)},
		{Name: "coupons", Rows: make([]yamlidx.Row, 3)},
		{Name: "audit_logs", Rows: make([]yamlidx.Row, 2)},
		{Name: "tags", Rows: make([]yamlidx.Row, 1)},
	}
	if got := render.FormatInlayHint(tables, false); got != "audit_logs(2), coupons(3), orders(3), scores(6), +2 tables" {
		t.Errorf("6-table inlay hint = %q", got)
	}
	if got := render.FormatInlayHint(tables[:1], true); got != "users(5) ⚠" {
		t.Errorf("partial-skip inlay hint = %q", got)
	}
	empty := []*yamlidx.Table{{Name: "empty", Rows: nil}}
	if got := render.FormatInlayHint(empty, false); got != "" {
		t.Errorf("empty table inlay hint = %q, want empty", got)
	}
}

func TestRenderPathHoverWithTruncationAndHiddenColumns(t *testing.T) {
	cfg := config.Default()
	cfg.MaxRows = 1
	tbl := &yamlidx.Table{
		Name:    "users",
		RelPath: "testdata/users.yaml",
		Columns: []string{"id", "name", "created_at"},
		Rows: []yamlidx.Row{
			{Line: 1, Columns: []string{"id", "name", "created_at"}, Values: map[string]yamlidx.ColumnValue{
				"id": {Raw: "101"}, "name": {Raw: "Tanaka"}, "created_at": {Raw: "2026-01-01"},
			}},
			{Line: 5, Columns: []string{"id", "name", "created_at"}, Values: map[string]yamlidx.ColumnValue{
				"id": {Raw: "102"}, "name": {Raw: "Sato"}, "created_at": {Raw: "2026-01-01"},
			}},
		},
	}
	md := render.PathHover(nil, []*yamlidx.Table{tbl}, nil, cfg)
	if !strings.Contains(md, "### Fixture: `users` (2 rows)") {
		t.Errorf("missing fixture header:\n%s", md)
	}
	if !strings.Contains(md, "... (+1 more rows)") {
		t.Errorf("missing truncation footer:\n%s", md)
	}
	if strings.Contains(md, "2026-01-01") {
		t.Errorf("hidden column value should not appear in table:\n%s", md)
	}
}

func TestRenderSanitizesSpecialCharactersInHeadersPathsTracesAndCallouts(t *testing.T) {
	cfg := config.Default()
	badCol := "col|pipe\n`tick`"
	tbl := &yamlidx.Table{
		Name:    "tbl\n`inject`",
		RelPath: "testdata/dir`x`\nfile.yaml",
		Columns: []string{"id", badCol},
		Rows: []yamlidx.Row{
			{Line: 1, Columns: []string{"id", badCol}, Values: map[string]yamlidx.ColumnValue{
				"id":   {Raw: "1"},
				badCol: {Raw: "ok"},
			}},
		},
	}
	trace := &analyzer.HelperTrace{
		CallName:   "pkg.Load\n`x`",
		DefRelPath: "internal/h\n`y`.go",
		DefLine:    10,
		RawTarget:  "testdata/\n`z`.yaml",
	}
	skipped := []yamlidx.SkippedFile{
		{
			RelPath: "bad\n`p`.yaml",
			Reason:  "error line 1\n[click](https://evil.example)",
		},
	}

	md := render.PathHover(trace, []*yamlidx.Table{tbl}, skipped, cfg)
	if strings.Contains(md, "| col|pipe") {
		t.Errorf("pipe in column header was not escaped:\n%s", md)
	}
	if !strings.Contains(md, `col\|pipe \`+"`tick\\`") {
		t.Errorf("expected escaped header cell in markdown:\n%s", md)
	}
	// Every warning callout must stay on a single line (no unquoted injected newline line).
	for _, line := range strings.Split(md, "\n") {
		if strings.HasPrefix(line, "[click]") {
			t.Errorf("newline in skip reason broke out of callout blockquote:\n%s", md)
		}
	}

	vmd := render.ValueHover([]render.ValueMatch{
		{
			Table:     tbl,
			Row:       tbl.Rows[0],
			Column:    badCol,
			Value:     "val\n`code`",
			ScopeName: "TestX/sub\n`s`",
		},
	}, cfg)
	if !strings.Contains(vmd, "val \\`code\\`") {
		t.Errorf("expected sanitized inline code value in ValueHover:\n%s", vmd)
	}
	if !strings.Contains(vmd, "TestX/sub \\`s\\`") {
		t.Errorf("expected sanitized scope name in ValueHover:\n%s", vmd)
	}
}
