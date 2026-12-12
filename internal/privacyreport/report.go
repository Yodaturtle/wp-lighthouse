// Package privacyreport implements the uniform structure of privacy reports
// "privacy-report/1": the types, the fixed terms, the flags that follow from the values, the
// check of reports written by others, and the Markdown and PDF layout. It knows nothing of the
// application that uses it; the labels of the terms come from a function the caller passes.
package privacyreport

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// Schema is the version of the structure.
const Schema = "privacy-report/1"

// Limits of a report that is passed between applications.
const (
	MaxCategories = 200
	MaxText       = 2000
	MaxList       = 100
	MaxBytes      = 1 << 20
)

// Report is one privacy report.
type Report struct {
	Schema       string              `json:"schema"`
	Application  string              `json:"application"`
	Kind         string              `json:"kind"`
	Version      string              `json:"version"`
	Installation string              `json:"installation"`
	Created      string              `json:"created"`
	Scope        string              `json:"scope"`
	Categories   []Category          `json:"categories"`
	Notices      map[string][]string `json:"notices"`
}

// Category is one kind of data with its fifteen attributes.
type Category struct {
	ID        string     `json:"id"`
	Title     string     `json:"title"`
	Type      string     `json:"type"`
	State     string     `json:"state"`
	Persons   []string   `json:"persons"`
	Fields    []Field    `json:"fields"`
	Purpose   string     `json:"purpose"`
	Origin    []Term     `json:"origin"`
	Storage   []Term     `json:"storage"`
	Retention Retention  `json:"retention"`
	Deletion  Term       `json:"deletion"`
	Access    []string   `json:"access"`
	Transfer  []Transfer `json:"transfer"`
	Flags     []string   `json:"flags"`
	Note      string     `json:"note"`
}

// Field is a data field with its flags.
type Field struct {
	Name  string   `json:"name"`
	Flags []string `json:"flags"`
}

// Term is a fixed term with an explaining text.
type Term struct {
	Term string `json:"term"`
	Text string `json:"text"`
}

// Retention says how long the data are kept. Value and Unit are set for a period only.
type Retention struct {
	Kind     string  `json:"kind"`
	Value    *int    `json:"value"`
	Unit     *string `json:"unit"`
	From     string  `json:"from"`
	FromText string  `json:"from_text"`
	Setting  string  `json:"setting"`
	Text     string  `json:"text"`
}

// Transfer is one recipient of data.
type Transfer struct {
	Recipient string `json:"recipient"`
	Kind      string `json:"kind"`
	Data      string `json:"data"`
	Purpose   string `json:"purpose"`
	Location  string `json:"location"`
	Country   string `json:"country"`
	State     string `json:"state"`
}

// The fixed terms, in the order the report uses.
var (
	Kinds          = []string{"application", "wordpress_plugin", "connector"}
	Types          = []string{"content", "accounts", "communication", "files", "logs", "sessions", "technical", "environment"}
	States         = []string{"active", "disabled"}
	Origins        = []string{"self", "admin", "identity_provider", "import", "system", "external", "other"}
	Storages       = []string{"database", "files", "log_file", "stdout", "browser", "cookie", "memory", "external", "other"}
	RetentionKinds = []string{"period", "forever", "with_object", "session", "environment", "none"}
	Units          = []string{"minutes", "hours", "days", "months", "years"}
	Froms          = []string{"created", "last_activity", "end", "event"}
	Deletions      = []string{"automatic", "anonymized", "with_object", "manual", "environment", "none"}
	TransferKinds  = []string{"identity_provider", "mail_service", "external_api", "own_application", "payment", "other"}
	Locations      = []string{"eu", "third_country", "operator", "unknown"}
	// Flags in the order they are shown. FieldFlags may be set on a data field, NoticeFlags
	// appear among the notices.
	Flags       = []string{"forever", "environment", "third_party", "third_country", "disabled", "special", "minors", "free_text", "identifier", "unclassified"}
	FieldFlags  = []string{"special", "minors", "free_text", "identifier"}
	NoticeFlags = []string{"forever", "environment", "third_party", "third_country", "disabled", "special", "minors", "unclassified"}
	// serverStorage are storage locations on a server, where the operator has access.
	serverStorage = []string{"database", "files", "log_file", "stdout"}
)

func has(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func index(list []string, s string) int {
	for i, x := range list {
		if x == s {
			return i
		}
	}
	return len(list)
}

// Days is a period in days.
func Days(n int) (*int, *string) {
	unit := "days"
	return &n, &unit
}

// Hours is a period in hours.
func Hours(n int) (*int, *string) {
	unit := "hours"
	return &n, &unit
}

// Finish completes a report built by the application itself: empty lists instead of nil, the
// flags that follow from the values and the fields, the order of the categories by type and
// the notices. operator is the label that ends the access of data kept on a server; empty
// leaves the access as it is. unclassified names what the classification test found open.
func Finish(r Report, operator string, unclassified []string) Report {
	r.Schema = Schema
	for i := range r.Categories {
		c := &r.Categories[i]
		complete(c)
		if operator != "" && storedOnServer(*c) && (len(c.Access) == 0 || c.Access[len(c.Access)-1] != operator) {
			c.Access = append(c.Access, operator)
		}
		c.Flags = flagsOf(*c)
	}
	sort.SliceStable(r.Categories, func(i, j int) bool {
		return index(Types, r.Categories[i].Type) < index(Types, r.Categories[j].Type)
	})
	if unclassified == nil {
		unclassified = []string{}
	}
	r.Notices = notices(r.Categories, unclassified)
	return r
}

func storedOnServer(c Category) bool {
	for _, s := range c.Storage {
		if has(serverStorage, s.Term) {
			return true
		}
	}
	return false
}

// complete replaces missing lists by empty ones and clears what only a period carries.
func complete(c *Category) {
	if c.Persons == nil {
		c.Persons = []string{}
	}
	if c.Fields == nil {
		c.Fields = []Field{}
	}
	for i := range c.Fields {
		if c.Fields[i].Flags == nil {
			c.Fields[i].Flags = []string{}
		}
	}
	if c.Origin == nil {
		c.Origin = []Term{}
	}
	if c.Storage == nil {
		c.Storage = []Term{}
	}
	if c.Access == nil {
		c.Access = []string{}
	}
	if c.Transfer == nil {
		c.Transfer = []Transfer{}
	}
	if c.State == "" {
		c.State = "active"
	}
	if c.Retention.Kind != "period" {
		c.Retention.Value, c.Retention.Unit, c.Retention.From, c.Retention.FromText = nil, nil, "", ""
	} else if c.Retention.From != "event" {
		c.Retention.FromText = ""
	}
}

// flagsOf sets the flags of a category: those that follow from its values, those of its fields
// and "minors", which may be set on the category itself.
func flagsOf(c Category) []string {
	set := map[string]bool{}
	if has(c.Flags, "minors") {
		set["minors"] = true
	}
	if c.Retention.Kind == "forever" || c.Deletion.Term == "none" {
		set["forever"] = true
	}
	if c.Retention.Kind == "environment" || c.Deletion.Term == "environment" {
		set["environment"] = true
	}
	if c.State == "disabled" {
		set["disabled"] = true
	}
	for _, t := range c.Transfer {
		if t.State != "active" {
			continue
		}
		if t.Kind != "own_application" && t.Location != "operator" {
			set["third_party"] = true
		}
		if t.Location == "third_country" {
			set["third_country"] = true
		}
	}
	for _, f := range c.Fields {
		for _, flag := range f.Flags {
			if has(FieldFlags, flag) {
				set[flag] = true
			}
		}
	}
	out := []string{}
	for _, f := range Flags {
		if set[f] && f != "unclassified" {
			out = append(out, f)
		}
	}
	return out
}

func notices(cats []Category, unclassified []string) map[string][]string {
	out := map[string][]string{}
	for _, f := range NoticeFlags {
		out[f] = []string{}
	}
	for _, c := range cats {
		for _, f := range c.Flags {
			if _, ok := out[f]; ok && f != "unclassified" {
				out[f] = append(out[f], c.ID)
			}
		}
	}
	out["unclassified"] = unclassified
	return out
}

// ErrSchema is returned for a report of another or no structure.
var ErrSchema = errors.New("unknown structure")

var idPattern = regexp.MustCompile(`[^a-z0-9_]+`)

// Parse reads a report written by another application and keeps it within the structure: texts
// and lists are cut to the limits, unknown terms become "other" or a value that draws
// attention, and the flags and notices are worked out again from the values. Problems lists
// what had to be changed; a report of another structure is refused.
func Parse(raw []byte) (Report, []string, error) {
	if len(raw) > MaxBytes {
		return Report{}, nil, fmt.Errorf("report larger than %d bytes", MaxBytes)
	}
	var r Report
	if err := json.Unmarshal(raw, &r); err != nil {
		return Report{}, nil, err
	}
	if r.Schema != Schema {
		return Report{}, nil, ErrSchema
	}
	var problems []string
	note := func(format string, args ...any) {
		if len(problems) < 50 {
			problems = append(problems, fmt.Sprintf(format, args...))
		}
	}
	for _, s := range []*string{&r.Application, &r.Version, &r.Installation, &r.Created, &r.Scope} {
		*s = clip(*s)
	}
	if !has(Kinds, r.Kind) {
		note("kind %q", r.Kind)
		r.Kind = "wordpress_plugin"
	}
	if len(r.Categories) > MaxCategories {
		note("%d categories, %d kept", len(r.Categories), MaxCategories)
		r.Categories = r.Categories[:MaxCategories]
	}
	seen := map[string]bool{}
	for i := range r.Categories {
		c := &r.Categories[i]
		c.ID = idPattern.ReplaceAllString(strings.ToLower(clip(c.ID)), "_")
		if c.ID == "" || seen[c.ID] {
			c.ID = fmt.Sprintf("category_%d", i+1)
		}
		seen[c.ID] = true
		c.Title, c.Purpose, c.Note = clip(c.Title), clip(c.Purpose), clip(c.Note)
		if !has(Types, c.Type) {
			note("%s: type %q", c.ID, c.Type)
			c.Type = "technical"
		}
		if !has(States, c.State) {
			c.State = "active"
		}
		c.Persons, c.Access = clipList(c.Persons), clipList(c.Access)
		if len(c.Fields) > MaxList {
			c.Fields = c.Fields[:MaxList]
		}
		for j := range c.Fields {
			c.Fields[j].Name = clip(c.Fields[j].Name)
			c.Fields[j].Flags = only(c.Fields[j].Flags, FieldFlags)
		}
		c.Origin = terms(c.Origin, Origins)
		c.Storage = terms(c.Storage, Storages)
		ret := &c.Retention
		ret.Setting, ret.Text, ret.FromText = clip(ret.Setting), clip(ret.Text), clip(ret.FromText)
		if !has(RetentionKinds, ret.Kind) {
			note("%s: retention %q", c.ID, ret.Kind)
			ret.Kind = "forever"
		}
		if ret.Kind == "period" {
			if ret.Value == nil || *ret.Value < 0 || ret.Unit == nil || !has(Units, *ret.Unit) {
				note("%s: retention period without value or unit", c.ID)
			}
			if !has(Froms, ret.From) {
				ret.From = ""
			}
		}
		c.Deletion.Text = clip(c.Deletion.Text)
		if !has(Deletions, c.Deletion.Term) {
			note("%s: deletion %q", c.ID, c.Deletion.Term)
			c.Deletion.Term = "none"
		}
		if len(c.Transfer) > MaxList {
			c.Transfer = c.Transfer[:MaxList]
		}
		for j := range c.Transfer {
			t := &c.Transfer[j]
			t.Recipient, t.Data, t.Purpose, t.Country = clip(t.Recipient), clip(t.Data), clip(t.Purpose), clip(t.Country)
			if !has(TransferKinds, t.Kind) {
				t.Kind = "other"
			}
			if !has(Locations, t.Location) {
				t.Location = "unknown"
			}
			if !has(States, t.State) {
				t.State = "active"
			}
			if t.Location != "third_country" {
				t.Country = ""
			}
		}
		c.Flags = only(c.Flags, Flags)
	}
	var open []string
	if r.Notices != nil {
		open = clipList(r.Notices["unclassified"])
	}
	r = Finish(r, "", open)
	return r, problems, nil
}

func clip(s string) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= MaxText {
		return s
	}
	return string([]rune(s)[:MaxText]) + "…"
}

func clipList(list []string) []string {
	if len(list) > MaxList {
		list = list[:MaxList]
	}
	out := make([]string, 0, len(list))
	for _, s := range list {
		if s = clip(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func only(list, allowed []string) []string {
	out := []string{}
	for _, s := range list {
		if has(allowed, s) && !has(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func terms(list []Term, allowed []string) []Term {
	if len(list) > MaxList {
		list = list[:MaxList]
	}
	out := make([]Term, 0, len(list))
	for _, t := range list {
		t.Text = clip(t.Text)
		if !has(allowed, t.Term) {
			if t.Text == "" {
				t.Text = clip(t.Term)
			}
			t.Term = "other"
		}
		out = append(out, t)
	}
	return out
}
