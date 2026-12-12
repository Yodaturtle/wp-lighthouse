package app

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"lighthouse/internal/lang"
	"lighthouse/internal/pdfdoc"
)

// settingsProvider is the part of a settings form of a site that the privacy export reads.
type settingsProvider struct {
	Slug   string `json:"slug"`
	Title  string `json:"title"`
	Plugin *struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"plugin"`
	Tabs []struct {
		Key   string `json:"key"`
		Label string `json:"label"`
	} `json:"tabs"`
	Sections []struct {
		Key         string `json:"key"`
		Label       string `json:"label"`
		Tab         string `json:"tab"`
		Description string `json:"description"`
	} `json:"sections"`
	Fields []settingsField `json:"fields"`
}

type settingsField struct {
	Key      string          `json:"key"`
	Label    string          `json:"label"`
	Type     string          `json:"type"`
	Tab      string          `json:"tab"`
	Section  string          `json:"section"`
	Unit     string          `json:"unit"`
	ReadOnly bool            `json:"readonly"`
	Value    json.RawMessage `json:"value"`
	Options  []struct {
		Value any    `json:"value"`
		Label string `json:"label"`
	} `json:"options"`
	Labels []struct {
		Value any    `json:"value"`
		Label string `json:"label"`
	} `json:"labels"`
	Columns []settingsField `json:"columns"`
}

// privacyTabNames are the names a tab with a privacy report goes by.
var privacyTabNames = map[string]bool{"privacy": true, "dsgvo": true, "datenschutz": true, "gdpr": true}

// privacyTab returns the key of the tab holding the privacy report of a plugin, or "". Such a
// tab goes by one of the names above and only shows things: a tab of that name with settings
// in it (the privacy page of WordPress, a cookie banner) is no report.
func (p settingsProvider) privacyTab() string {
	for _, t := range p.Tabs {
		if !privacyTabNames[strings.ToLower(strings.TrimSpace(t.Key))] && !privacyTabNames[strings.ToLower(strings.TrimSpace(t.Label))] {
			continue
		}
		shown, report := 0, true
		for _, f := range p.Fields {
			if f.Tab != t.Key {
				continue
			}
			switch {
			case f.Type == "info" || (f.Type == "rows" && f.ReadOnly):
				shown++
			case f.Type == "action":
			default:
				report = false
			}
		}
		if report && shown > 0 {
			return t.Key
		}
	}
	return ""
}

// pluginReport lays out the privacy tab of one plugin: its name and version, and its sections
// with their fields in the order the plugin gives them.
func pluginReport(p settingsProvider, tab string) (title, version string, sections []pdfdoc.Section) {
	title = p.Title
	if title == "" {
		title = p.Slug
	}
	if p.Plugin != nil {
		version = p.Plugin.Version
	}
	inTab := func(f settingsField) bool { return f.Tab == tab }
	// Sections in their order; fields without a declared section follow under their own heading.
	order := []string{}
	labels := map[string]string{}
	descs := map[string]string{}
	for _, s := range p.Sections {
		if s.Tab != tab {
			continue
		}
		order = append(order, s.Key)
		labels[s.Key] = s.Label
		descs[s.Key] = s.Description
	}
	for _, f := range p.Fields {
		if inTab(f) {
			if _, ok := labels[f.Section]; !ok {
				order = append(order, f.Section)
				labels[f.Section] = f.Section
			}
		}
	}
	for _, key := range order {
		var blocks []pdfdoc.Block
		if descs[key] != "" {
			blocks = append(blocks, pdfdoc.Block{Text: descs[key]})
		}
		var pairs []pdfdoc.Pair
		flush := func() {
			if len(pairs) > 0 {
				blocks = append(blocks, pdfdoc.Block{Pairs: pairs})
				pairs = nil
			}
		}
		for _, f := range p.Fields {
			if !inTab(f) || f.Section != key || skipInReport(f) {
				continue
			}
			if f.Type == "rows" {
				flush()
				if t := rowsTable(f); t != nil {
					if f.Label != "" {
						blocks = append(blocks, pdfdoc.Block{Text: f.Label})
					}
					blocks = append(blocks, pdfdoc.Block{Table: t})
				}
				continue
			}
			pairs = append(pairs, pdfdoc.Pair{Label: f.Label, Value: fieldText(f, f.Value)})
		}
		flush()
		if len(blocks) == 0 {
			continue
		}
		heading := labels[key]
		if heading == "" {
			heading = title
		}
		sections = append(sections, pdfdoc.Section{Title: heading, Level: 2, Blocks: blocks})
	}
	return title, version, sections
}

// pluginHead is the heading of a plugin report inside a document.
func pluginHead(title, version string, facts ...pdfdoc.Pair) pdfdoc.Section {
	head := pdfdoc.Section{Title: title, Level: 1}
	if version != "" {
		facts = append([]pdfdoc.Pair{{Label: lang.T("privacy.meta_version", nil), Value: version}}, facts...)
	}
	if len(facts) > 0 {
		head.Blocks = []pdfdoc.Block{{Pairs: facts}}
	}
	return head
}

// skipInReport leaves out what is no part of the report itself: actions, secrets and the
// copy of the report kept for a Markdown export.
func skipInReport(f settingsField) bool {
	return f.Type == "action" || f.Type == "secret" || strings.HasSuffix(f.Key, "_markdown")
}

// fieldText shows a value as text, with the names of chosen options.
func fieldText(f settingsField, raw json.RawMessage) string {
	var v any
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil || v == nil {
		return ""
	}
	name := func(x any) string {
		s := fmt.Sprint(x)
		for _, o := range f.Options {
			if fmt.Sprint(o.Value) == s {
				return o.Label
			}
		}
		for _, o := range f.Labels {
			if fmt.Sprint(o.Value) == s {
				return o.Label
			}
		}
		return s
	}
	switch x := v.(type) {
	case bool:
		if x {
			return lang.T("common.yes", nil)
		}
		return lang.T("common.no", nil)
	case string:
		if f.Type == "select" || f.Type == "radio" {
			return name(x)
		}
		return withUnit(x, f.Unit)
	case float64:
		return withUnit(strconv.FormatFloat(x, 'f', -1, 64), f.Unit)
	case []any:
		parts := make([]string, 0, len(x))
		for _, e := range x {
			parts = append(parts, name(e))
		}
		return strings.Join(parts, ", ")
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, k+": "+fmt.Sprint(x[k]))
		}
		return strings.Join(parts, "; ")
	}
	return fmt.Sprint(v)
}

func withUnit(s, unit string) string {
	if unit == "" || s == "" {
		return s
	}
	return s + " " + unit
}

// rowsTable turns a table field into a table.
func rowsTable(f settingsField) *pdfdoc.Table {
	if len(f.Columns) == 0 {
		return nil
	}
	var rows []map[string]json.RawMessage
	if json.Unmarshal(f.Value, &rows) != nil {
		return nil
	}
	t := &pdfdoc.Table{}
	for _, c := range f.Columns {
		t.Columns = append(t.Columns, c.Label)
	}
	for _, r := range rows {
		cells := make([]string, len(f.Columns))
		for i, c := range f.Columns {
			cells[i] = fieldText(c, r[c.Key])
		}
		t.Rows = append(t.Rows, cells)
	}
	return t
}
