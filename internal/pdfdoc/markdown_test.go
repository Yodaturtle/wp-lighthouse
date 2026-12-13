package pdfdoc

import (
	"strings"
	"testing"
)

func TestMarkdown(t *testing.T) {
	d := Document{Title: "Bericht", Facts: []Pair{{"Seite", "Alpha"}}, Sections: []Section{
		{Title: "Plugins", Level: 1, Blocks: []Block{{Table: &Table{Columns: []string{"Name", "Version"}, Rows: [][]string{{"A|B", "1.0"}, {"<script>", ""}}}}}},
		{Title: "Einstellungen", Level: 2, Blocks: []Block{{Text: "Zeile\nzwei *fett*"}, {Pairs: []Pair{{"Kommentare", "ja"}}}}},
	}}
	md := Markdown(d)
	for _, want := range []string{"# Bericht", "- **Seite:** Alpha", "## Plugins", "| Name | Version |", "| A\\|B | 1.0 |", "&lt;script&gt;", "### Einstellungen", "Zeile zwei \\*fett\\*", "- **Kommentare:** ja"} {
		if !strings.Contains(md, want) {
			t.Errorf("missing %q in\n%s", want, md)
		}
	}
}
