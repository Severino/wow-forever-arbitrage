package cli

import (
	"io"
	"strings"
	"unicode/utf8"
)

// Align is the horizontal alignment of a column.
type Align int

// Column alignments.
const (
	Left Align = iota
	Right
)

// Column describes one table column.
type Column struct {
	Title    string
	Align    Align
	MaxWidth int // 0 means unlimited; longer cells are cut with an ellipsis
}

// Table renders rows as a box-drawn table.
type Table struct {
	Columns []Column
	Rows    [][]string
}

// Render writes the table to w.
func (t Table) Render(w io.Writer) error {
	widths := t.widths()
	var b strings.Builder
	b.WriteString(border(widths, "┌", "┬", "┐"))
	b.WriteString(t.line(widths, t.titles()))
	b.WriteString(border(widths, "├", "┼", "┤"))
	for _, row := range t.Rows {
		b.WriteString(t.line(widths, row))
	}
	b.WriteString(border(widths, "└", "┴", "┘"))
	_, err := io.WriteString(w, b.String())
	return err
}

func (t Table) titles() []string {
	titles := make([]string, len(t.Columns))
	for i, c := range t.Columns {
		titles[i] = c.Title
	}
	return titles
}

func (t Table) widths() []int {
	widths := make([]int, len(t.Columns))
	for i, c := range t.Columns {
		widths[i] = utf8.RuneCountInString(c.Title)
	}
	for _, row := range t.Rows {
		for i := range t.Columns {
			widths[i] = max(widths[i], utf8.RuneCountInString(t.cell(row, i)))
		}
	}
	return widths
}

// cell returns the (possibly truncated) content of column i.
func (t Table) cell(row []string, i int) string {
	if i >= len(row) {
		return ""
	}
	return truncate(row[i], t.Columns[i].MaxWidth)
}

func (t Table) line(widths []int, row []string) string {
	var b strings.Builder
	b.WriteString("│")
	for i, c := range t.Columns {
		text := t.cell(row, i)
		pad := strings.Repeat(" ", widths[i]-utf8.RuneCountInString(text))
		b.WriteString(" ")
		if c.Align == Right {
			b.WriteString(pad + text)
		} else {
			b.WriteString(text + pad)
		}
		b.WriteString(" │")
	}
	b.WriteString("\n")
	return b.String()
}

func border(widths []int, left, mid, right string) string {
	parts := make([]string, len(widths))
	for i, w := range widths {
		parts[i] = strings.Repeat("─", w+2)
	}
	return left + strings.Join(parts, mid) + right + "\n"
}

func truncate(s string, maxWidth int) string {
	if maxWidth <= 0 || utf8.RuneCountInString(s) <= maxWidth {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxWidth-1]) + "…"
}
