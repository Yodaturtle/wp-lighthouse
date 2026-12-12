package privacyreport

import (
	"strings"
	"time"

	"lighthouse/internal/lang"
	"lighthouse/internal/pdfdoc"
)

// Labels returns the label for a key: "title", "scope", "notices", "none", "disabled",
// "country" (with {country}), "head.<key>", "attr.<key>", "kind.<term>", "type.<term>",
// "origin.<term>", "storage.<term>", "deletion.<term>", "transfer.<term>",
// "location.<term>", "state.<term>", "flag.<term>" and, for merged reports, "merged.<key>".
type Labels func(key string) string

// Header keys in the order of the report.
var headKeys = []string{"application", "kind", "version", "installation", "created", "schema"}

// Created formats the time of a report for people; a value that is not a time stays as it is.
func Created(r Report, loc *time.Location) string {
	t, err := time.Parse(time.RFC3339, r.Created)
	if err != nil {
		return r.Created
	}
	return lang.DateTimeZone(t.In(loc))
}

// Head is the header of a report as pairs of label and value, without the scope.
func Head(r Report, l Labels, loc *time.Location) []pdfdoc.Pair {
	values := map[string]string{
		"application": r.Application, "kind": l("kind." + r.Kind), "version": r.Version,
		"installation": r.Installation, "created": Created(r, loc), "schema": r.Schema,
	}
	out := make([]pdfdoc.Pair, 0, len(headKeys))
	for _, k := range headKeys {
		out = append(out, pdfdoc.Pair{Label: l("head." + k), Value: orDash(values[k])})
	}
	return out
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "–"
	}
	return s
}

func termText(t Term, l Labels, group string) string {
	label := l(group + "." + t.Term)
	if t.Text != "" {
		return label + " – " + t.Text
	}
	return label
}

// FlagsText names flags with their labels.
func FlagsText(flags []string, l Labels) string {
	parts := make([]string, len(flags))
	for i, f := range flags {
		parts[i] = l("flag." + f)
	}
	return strings.Join(parts, ", ")
}

// TransferText describes one recipient: "Recipient (kind, location): data – purpose".
func TransferText(t Transfer, l Labels) string {
	where := l("location." + t.Location)
	if t.Location == "third_country" && t.Country != "" {
		where = strings.ReplaceAll(l("country"), "{country}", t.Country)
	}
	inside := l("transfer."+t.Kind) + ", " + where
	if t.State == "disabled" {
		inside += ", " + l("disabled")
	}
	s := t.Recipient + " (" + inside + ")"
	if t.Data != "" {
		s += ": " + t.Data
	}
	if t.Purpose != "" {
		s += " – " + t.Purpose
	}
	return s
}

// Attributes are the attributes 5 to 13 of a category as pairs, with the flags first and the
// note last when the category has them.
func Attributes(c Category, l Labels) []pdfdoc.Pair {
	none := l("none")
	list := func(items []string, sep string) string {
		if len(items) == 0 {
			return none
		}
		return strings.Join(items, sep)
	}
	fields := make([]string, len(c.Fields))
	for i, f := range c.Fields {
		fields[i] = f.Name
		if len(f.Flags) > 0 {
			fields[i] += " (" + FlagsText(f.Flags, l) + ")"
		}
	}
	origin := make([]string, len(c.Origin))
	for i, t := range c.Origin {
		origin[i] = termText(t, l, "origin")
	}
	storage := make([]string, len(c.Storage))
	for i, t := range c.Storage {
		storage[i] = termText(t, l, "storage")
	}
	transfer := make([]string, len(c.Transfer))
	for i, t := range c.Transfer {
		transfer[i] = TransferText(t, l)
	}
	var out []pdfdoc.Pair
	if len(c.Flags) > 0 {
		out = append(out, pdfdoc.Pair{Label: l("attr.flags"), Value: FlagsText(c.Flags, l)})
	}
	out = append(out,
		pdfdoc.Pair{Label: l("attr.persons"), Value: list(c.Persons, ", ")},
		pdfdoc.Pair{Label: l("attr.fields"), Value: list(fields, "; ")},
		pdfdoc.Pair{Label: l("attr.purpose"), Value: orDash(c.Purpose)},
		pdfdoc.Pair{Label: l("attr.origin"), Value: list(origin, ", ")},
		pdfdoc.Pair{Label: l("attr.storage"), Value: list(storage, ", ")},
		pdfdoc.Pair{Label: l("attr.retention"), Value: orDash(c.Retention.Text)},
		pdfdoc.Pair{Label: l("attr.deletion"), Value: termText(c.Deletion, l, "deletion")},
		pdfdoc.Pair{Label: l("attr.access"), Value: list(c.Access, ", ")},
		pdfdoc.Pair{Label: l("attr.transfer"), Value: list(transfer, "; ")},
	)
	if c.Note != "" {
		out = append(out, pdfdoc.Pair{Label: l("attr.note"), Value: c.Note})
	}
	return out
}

// NoticeLines are the notices of a report, one per flag with the titles of the categories;
// nil when there are none.
func NoticeLines(r Report, l Labels) []pdfdoc.Pair {
	titles := map[string]string{}
	for _, c := range r.Categories {
		titles[c.ID] = c.Title
	}
	var out []pdfdoc.Pair
	for _, f := range NoticeFlags {
		ids := r.Notices[f]
		if len(ids) == 0 {
			continue
		}
		names := make([]string, len(ids))
		for i, id := range ids {
			names[i] = id
			if t, ok := titles[id]; ok && f != "unclassified" {
				names[i] = t
			}
		}
		out = append(out, pdfdoc.Pair{Label: l("flag." + f), Value: strings.Join(names, ", ")})
	}
	return out
}

// byType groups the categories under their type, in the order of the types.
func byType(r Report) [][]Category {
	var out [][]Category
	for _, t := range Types {
		var group []Category
		for _, c := range r.Categories {
			if c.Type == t {
				group = append(group, c)
			}
		}
		if len(group) > 0 {
			out = append(out, group)
		}
	}
	return out
}

// Markdown renders a report in the fixed layout of the structure.
func Markdown(r Report, l Labels, loc *time.Location) string {
	var b strings.Builder
	line := func(s string) { b.WriteString(s + "\n") }
	line("# " + l("title"))
	line("")
	for _, p := range Head(r, l, loc) {
		line("- **" + p.Label + ":** " + p.Value)
	}
	line("")
	line("## " + l("head.scope"))
	line("")
	line(orDash(r.Scope))
	for _, group := range byType(r) {
		line("")
		line("## " + l("type."+group[0].Type))
		for _, c := range group {
			line("")
			line("### " + c.Title)
			line("")
			for _, p := range Attributes(c, l) {
				line("- **" + p.Label + ":** " + p.Value)
			}
		}
	}
	line("")
	line("## " + l("notices"))
	line("")
	notices := NoticeLines(r, l)
	if len(notices) == 0 {
		line(l("none"))
	}
	for _, p := range notices {
		line("- **" + p.Label + ":** " + p.Value)
	}
	return b.String()
}

// Sections lays a report out for a PDF document. base is the level of the parts of the report:
// 1 in a document of its own, 2 inside a merged document.
func Sections(r Report, l Labels, base int) []pdfdoc.Section {
	out := []pdfdoc.Section{{Title: l("head.scope"), Level: base, Blocks: []pdfdoc.Block{{Text: orDash(r.Scope)}}}}
	for _, group := range byType(r) {
		out = append(out, pdfdoc.Section{Title: l("type." + group[0].Type), Level: base})
		for _, c := range group {
			out = append(out, pdfdoc.Section{Title: c.Title, Level: base + 1, Blocks: []pdfdoc.Block{{Pairs: Attributes(c, l)}}})
		}
	}
	notices := NoticeLines(r, l)
	block := pdfdoc.Block{Pairs: notices}
	if len(notices) == 0 {
		block = pdfdoc.Block{Text: l("none")}
	}
	return append(out, pdfdoc.Section{Title: l("notices"), Level: base, Blocks: []pdfdoc.Block{block}})
}

// Document lays one report out as a PDF document of its own.
func Document(r Report, l Labels, loc *time.Location, pageLabel string) pdfdoc.Document {
	created, _ := time.Parse(time.RFC3339, r.Created)
	return pdfdoc.Document{
		Title: l("title"), Author: r.Application, Created: created.In(loc), PageLabel: pageLabel,
		Header: r.Application + " · " + r.Version,
		Facts:  Head(r, l, loc), Sections: Sections(r, l, 1),
	}
}

// Part is one report inside a merged document, with what the merging side knows about it
// (the site and when it was read, for example).
type Part struct {
	Report Report
	Title  string
	Extra  []pdfdoc.Pair
	// Of names where the report comes from in the overviews, e.g. "Plugin – Site".
	Of string
}

// Overview are the two overviews of a merged document: all transfers that are set up, and the
// notices of all reports.
func Overview(parts []Part, l Labels) []pdfdoc.Section {
	t := &pdfdoc.Table{Columns: []string{l("merged.recipient"), l("merged.kind"), l("merged.location"), l("merged.state"), l("merged.application"), l("merged.category")}}
	for _, p := range parts {
		for _, c := range p.Report.Categories {
			for _, tr := range c.Transfer {
				where := l("location." + tr.Location)
				if tr.Location == "third_country" && tr.Country != "" {
					where = strings.ReplaceAll(l("country"), "{country}", tr.Country)
				}
				t.Rows = append(t.Rows, []string{tr.Recipient, l("transfer." + tr.Kind), where, l("state." + tr.State), p.Of, c.Title})
			}
		}
	}
	transfers := pdfdoc.Block{Table: t}
	if len(t.Rows) == 0 {
		transfers = pdfdoc.Block{Text: l("none")}
	}
	var pairs []pdfdoc.Pair
	for _, f := range NoticeFlags {
		var names []string
		for _, p := range parts {
			titles := map[string]string{}
			for _, c := range p.Report.Categories {
				titles[c.ID] = c.Title
			}
			for _, id := range p.Report.Notices[f] {
				name := id
				if t, ok := titles[id]; ok && f != "unclassified" {
					name = t
				}
				names = append(names, name+" ("+p.Of+")")
			}
		}
		if len(names) > 0 {
			pairs = append(pairs, pdfdoc.Pair{Label: l("flag." + f), Value: strings.Join(names, ", ")})
		}
	}
	notices := pdfdoc.Block{Pairs: pairs}
	if len(pairs) == 0 {
		notices = pdfdoc.Block{Text: l("none")}
	}
	return []pdfdoc.Section{
		{Title: l("merged.transfers"), Level: 1, Blocks: []pdfdoc.Block{transfers}},
		{Title: l("merged.notices"), Level: 1, Blocks: []pdfdoc.Block{notices}},
	}
}

// PartSections lays one report out inside a merged document: its header, then its parts.
func PartSections(p Part, l Labels, loc *time.Location) []pdfdoc.Section {
	head := append(Head(p.Report, l, loc), p.Extra...)
	out := []pdfdoc.Section{{Title: p.Title, Level: 1, Blocks: []pdfdoc.Block{{Pairs: head}}}}
	return append(out, Sections(p.Report, l, 2)...)
}
