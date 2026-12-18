package cli

import (
	"strings"
	"testing"
)

func TestTableRender(t *testing.T) {
	table := Table{
		Columns: []Column{{Title: "Item"}, {Title: "Preis", Align: Right}, {Title: "Notiz", MaxWidth: 5}},
		Rows: [][]string{
			{"Leinenstoff", "1g 00s 00c", "abcdefgh"},
			{"Öl", "5c"},
		},
	}
	var b strings.Builder
	if err := table.Render(&b); err != nil {
		t.Fatal(err)
	}
	want := `┌─────────────┬────────────┬───────┐
│ Item        │      Preis │ Notiz │
├─────────────┼────────────┼───────┤
│ Leinenstoff │ 1g 00s 00c │ abcd… │
│ Öl          │         5c │       │
└─────────────┴────────────┴───────┘
`
	if b.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", b.String(), want)
	}
}

func TestTruncate(t *testing.T) {
	if truncate("Großer Trank", 6) != "Große…" {
		t.Errorf("got %q", truncate("Großer Trank", 6))
	}
	if truncate("kurz", 0) != "kurz" || truncate("kurz", 4) != "kurz" {
		t.Error("should not truncate")
	}
}
