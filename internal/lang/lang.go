// Package lang holds the language pack shared by the web interface and the server. The
// interface reads the file through i18next; the server uses the same keys for texts it renders
// itself (mails, messages of the API) and follows the i18next conventions for them:
// {name} placeholders and plural forms in "<key>_one" and "<key>_other", chosen by "count".
// There is one file per language. The instance has a language of its own; a person may choose
// another one for the interface.
package lang

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

//go:embed de.json
var deJSON []byte

//go:embed en.json
var enJSON []byte

// Base is the language every text exists in. A text that another language lacks is shown in it.
const Base = "de"

// Language is the pack of one language.
type Language struct {
	code  string
	texts map[string]string
}

var languages = map[string]*Language{
	"de": load("de", deJSON),
	"en": load("en", enJSON),
}

// texts is the pack of the base language.
var texts = languages[Base].texts

// instance holds the language the instance speaks where no person chose one: on the sign-in
// page, in mails, in documents and in texts for sites and coupled instances.
var instance atomic.Pointer[Language]

func load(code string, raw []byte) *Language {
	var nested map[string]any
	if err := json.Unmarshal(raw, &nested); err != nil {
		panic("lang: " + code + ".json is not valid JSON: " + err.Error())
	}
	out := map[string]string{}
	flatten("", nested, out)
	return &Language{code: code, texts: out}
}

func flatten(prefix string, in map[string]any, out map[string]string) {
	for k, v := range in {
		switch val := v.(type) {
		case map[string]any:
			flatten(prefix+k+".", val, out)
		case string:
			out[prefix+k] = val
		}
	}
}

// Codes lists the languages there are, the base language first.
func Codes() []string { return []string{"de", "en"} }

// Valid reports whether there is a pack for the code.
func Valid(code string) bool { return languages[code] != nil }

// SetDefault chooses the language of the instance; an unknown code leaves it as it is.
func SetDefault(code string) {
	if l := languages[code]; l != nil {
		instance.Store(l)
	}
}

// Default is the language of the instance.
func Default() *Language {
	if l := instance.Load(); l != nil {
		return l
	}
	return languages[Base]
}

// In returns the pack of a language, and that of the instance for an unknown or empty code.
func In(code string) *Language {
	if l := languages[code]; l != nil {
		return l
	}
	return Default()
}

// Code names the language, e.g. "de".
func (l *Language) Code() string { return l.code }

// Params are the values for the placeholders of a text.
type Params map[string]any

func (l *Language) text(key string) (string, bool) {
	if t, ok := l.texts[key]; ok {
		return t, true
	}
	t, ok := texts[key]
	return t, ok
}

// Has reports whether a key exists, directly or with plural forms.
func (l *Language) Has(key string) bool {
	_, ok := l.text(key)
	_, one := l.text(key + "_one")
	return ok || one
}

// Has reports whether a key exists in the language of the instance.
func Has(key string) bool { return Default().Has(key) }

var placeholder = regexp.MustCompile(`\{([a-zA-Z0-9_]+)\}`)

// T renders the text of a key. An unknown key renders as the key itself, so a gap is visible.
func (l *Language) T(key string, params Params) string {
	text, ok := l.text(key)
	if count, has := params["count"]; has {
		form := "_other"
		if n, isInt := toInt(count); isInt && n == 1 {
			form = "_one"
		}
		if t, found := l.text(key + form); found {
			text, ok = t, true
		}
	}
	if !ok {
		return key
	}
	if len(params) == 0 || !strings.Contains(text, "{") {
		return text
	}
	return placeholder.ReplaceAllStringFunc(text, func(m string) string {
		if v, found := params[m[1:len(m)-1]]; found {
			switch val := v.(type) {
			case string:
				return l.Render(val)
			case []string:
				parts := make([]string, len(val))
				for i, x := range val {
					parts[i] = l.Render(x)
				}
				return strings.Join(parts, ", ")
			case []any:
				parts := make([]string, len(val))
				for i, x := range val {
					if str, ok := x.(string); ok {
						parts[i] = l.Render(str)
					} else {
						parts[i] = fmt.Sprint(x)
					}
				}
				return strings.Join(parts, ", ")
			}
			return fmt.Sprint(v)
		}
		return m
	})
}

// T renders the text of a key in the language of the instance.
func T(key string, params Params) string { return Default().T(key, params) }

func toInt(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case float64:
		return int64(n), n == float64(int64(n))
	}
	return 0, false
}

// A reference stands for a text that is stored or passed on before it is shown: "@" + key,
// followed by a space and the values as JSON when there are any. The interface and Render turn
// it into the text of the language in use; a stored text that is no reference stays as it is.
//
//	Ref("jobs.label_core", Params{"version": "6.5"}) == `@jobs.label_core {"version":"6.5"}`
func Ref(key string, params Params) string {
	if len(params) == 0 {
		return "@" + key
	}
	b, err := json.Marshal(params)
	if err != nil {
		return "@" + key
	}
	return "@" + key + " " + string(b)
}

var refPattern = regexp.MustCompile(`^@([a-z][a-z0-9_]*\.[a-z0-9_]+)(?: (\{.*\}))?$`)

// IsRef reports whether s is a reference.
func IsRef(s string) bool { return refPattern.MatchString(s) }

// Parse splits a reference into its key and values.
func Parse(s string) (string, Params, bool) {
	m := refPattern.FindStringSubmatch(s)
	if m == nil {
		return "", nil, false
	}
	var params Params
	if m[2] != "" {
		if err := json.Unmarshal([]byte(m[2]), &params); err != nil {
			return "", nil, false
		}
	}
	return m[1], params, true
}

// Render turns a reference into its text; values that are references themselves are rendered
// first. Any other text is returned unchanged.
func (l *Language) Render(s string) string {
	key, params, ok := Parse(s)
	if !ok {
		return s
	}
	return l.T(key, params)
}

// Render turns a reference into its text in the language of the instance.
func Render(s string) string { return Default().Render(s) }

// RenderAll renders every reference in a value made of maps, slices and strings, as decoded
// from JSON. Texts leaving the instance pass through it, so the receiver needs no language pack.
func (l *Language) RenderAll(v any) any {
	switch val := v.(type) {
	case string:
		return l.Render(val)
	case map[string]any:
		for k, x := range val {
			val[k] = l.RenderAll(x)
		}
		return val
	case []any:
		for i, x := range val {
			val[i] = l.RenderAll(x)
		}
		return val
	}
	return v
}

// RenderAll renders every reference in a value in the language of the instance.
func RenderAll(v any) any { return Default().RenderAll(v) }

// Pair joins a label and a text as "label: text"; both may be references.
func Pair(label, text string) string {
	return Ref("texts.pair", Params{"label": label, "text": text})
}

// Date writes a day the way the language pack lays it out.
func (l *Language) Date(t time.Time) string {
	return t.Format(l.T("formats.date", nil))
}

// Date does the same in the language of the instance.
func Date(t time.Time) string { return Default().Date(t) }

// DateTime writes a day with the time to the minute.
func (l *Language) DateTime(t time.Time) string {
	return t.Format(l.T("formats.date_time", nil))
}

// DateTime does the same in the language of the instance.
func DateTime(t time.Time) string { return Default().DateTime(t) }

// DateTimeSeconds writes a day with the time to the second.
func (l *Language) DateTimeSeconds(t time.Time) string {
	return t.Format(l.T("formats.date_time_seconds", nil))
}

// DateTimeSeconds does the same in the language of the instance.
func DateTimeSeconds(t time.Time) string { return Default().DateTimeSeconds(t) }

// DateTimeZone writes a day with the time to the minute and the time zone.
func (l *Language) DateTimeZone(t time.Time) string {
	return t.Format(l.T("formats.date_time_zone", nil))
}

// DateTimeZone does the same in the language of the instance.
func DateTimeZone(t time.Time) string { return Default().DateTimeZone(t) }
