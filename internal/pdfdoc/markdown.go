package pdfdoc

import "strings"

// Markdown writes a document as Markdown: title, facts, then the sections with their
// paragraphs, lists of pairs and tables.
func Markdown(d Document) string {
	var b strings.Builder
	line := func(s string) { b.WriteString(s + "\n") }
	line("# " + mdText(d.Title))
	line("")
	for _, p := range d.Facts {
		line("- **" + mdText(p.Label) + ":** " + mdText(p.Value))
	}
	for _, s := range d.Sections {
		line("")
		level := min(max(s.Level, 1), 4) + 1
		line(strings.Repeat("#", level) + " " + mdText(s.Title))
		for _, bl := range s.Blocks {
			line("")
			switch {
			case bl.Table != nil:
				writeTable(&b, bl.Table)
			case len(bl.Pairs) > 0:
				for _, p := range bl.Pairs {
					line("- **" + mdText(p.Label) + ":** " + mdText(p.Value))
				}
			default:
				line(mdText(bl.Text))
			}
		}
	}
	return b.String()
}

func writeTable(b *strings.Builder, t *Table) {
	cell := func(s string) string { return strings.ReplaceAll(mdText(s), "|", "\\|") }
	cols := make([]string, len(t.Columns))
	for i, c := range t.Columns {
		cols[i] = cell(c)
	}
	b.WriteString("| " + strings.Join(cols, " | ") + " |\n")
	b.WriteString("|" + strings.Repeat(" --- |", len(cols)) + "\n")
	for _, r := range t.Rows {
		row := make([]string, len(cols))
		for i := range row {
			if i < len(r) {
				row[i] = cell(r[i])
			}
		}
		b.WriteString("| " + strings.Join(row, " | ") + " |\n")
	}
}

// mdText keeps a text on one line and stops it from being read as markup.
func mdText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return strings.NewReplacer("\\", "\\\\", "*", "\\*", "_", "\\_", "`", "\\`", "<", "&lt;", ">", "&gt;", "[", "\\[", "]", "\\]").Replace(s)
}
