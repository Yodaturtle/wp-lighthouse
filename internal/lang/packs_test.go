package lang

import (
	"regexp"
	"sort"
	"strings"
	"testing"
)

var (
	packPlaceholder = regexp.MustCompile(`\{[A-Za-z0-9_]+\}`)
	packMark        = regexp.MustCompile(`\[[a-z_]+\]`)
)

func sorted(found []string) string {
	sort.Strings(found)
	return strings.Join(found, " ")
}

// Every language holds exactly the keys of the base language, with the same placeholders,
// marks and line breaks, so that a text renders the same way in each of them.
func TestPacksMatchBase(t *testing.T) {
	base := languages[Base].texts
	for _, code := range Codes() {
		if code == Base {
			continue
		}
		other := languages[code].texts
		for key, text := range base {
			translated, ok := other[key]
			if !ok {
				t.Errorf("%s: %s is missing", code, key)
				continue
			}
			if text != "" && translated == "" {
				t.Errorf("%s: %s is empty", code, key)
			}
			if a, b := sorted(packPlaceholder.FindAllString(text, -1)), sorted(packPlaceholder.FindAllString(translated, -1)); a != b {
				t.Errorf("%s: %s has the placeholders %q, the base has %q", code, key, b, a)
			}
			if a, b := sorted(packMark.FindAllString(text, -1)), sorted(packMark.FindAllString(translated, -1)); a != b {
				t.Errorf("%s: %s has the marks %q, the base has %q", code, key, b, a)
			}
			if strings.Count(text, "\n") != strings.Count(translated, "\n") {
				t.Errorf("%s: %s differs in line breaks", code, key)
			}
			if strings.HasPrefix(key, "privacy.") && strings.Count(text, ";") != strings.Count(translated, ";") {
				t.Errorf("%s: %s lists a different number of items", code, key)
			}
		}
		for key := range other {
			if _, ok := base[key]; !ok {
				t.Errorf("%s: %s is not in the base language", code, key)
			}
		}
	}
}

// A language renders its own texts; a key it lacks falls back to the base language.
func TestLanguageChoice(t *testing.T) {
	if got := In("en").T("common.save", nil); got != "Save" {
		t.Errorf("en: %q", got)
	}
	if got := In("de").T("common.save", nil); got != "Speichern" {
		t.Errorf("de: %q", got)
	}
	if In("xx").Code() != Default().Code() {
		t.Errorf("an unknown language must give the default")
	}
	if got := In("en").T("common.days_n", Params{"count": 1}); got != "1 day" {
		t.Errorf("plural one: %q", got)
	}
	if got := In("en").T("common.days_n", Params{"count": 3}); got != "3 days" {
		t.Errorf("plural other: %q", got)
	}
	if !Valid("en") || Valid("xx") || Valid("") {
		t.Errorf("Valid")
	}
}
