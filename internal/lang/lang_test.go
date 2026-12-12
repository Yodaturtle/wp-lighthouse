package lang

import "testing"

func TestRendering(t *testing.T) {
	texts["test.plain"] = "Gespeichert"
	texts["test.value"] = "Seite {name} mit {name} und {missing}"
	texts["test.n_one"] = "{count} Seite"
	texts["test.n_other"] = "{count} Seiten"
	defer func() {
		for _, k := range []string{"test.plain", "test.value", "test.n_one", "test.n_other"} {
			delete(texts, k)
		}
	}()
	cases := []struct {
		key    string
		params Params
		want   string
	}{
		{"test.plain", nil, "Gespeichert"},
		{"test.value", Params{"name": "A"}, "Seite A mit A und {missing}"},
		{"test.n", Params{"count": 1}, "1 Seite"},
		{"test.n", Params{"count": 3}, "3 Seiten"},
		{"test.n", Params{"count": 0}, "0 Seiten"},
		{"test.unknown", nil, "test.unknown"},
	}
	for _, c := range cases {
		if got := T(c.key, c.params); got != c.want {
			t.Errorf("T(%q, %v) = %q, want %q", c.key, c.params, got, c.want)
		}
	}
	if !Has("test.n") || Has("test.none") {
		t.Error("Has does not see plural keys or sees missing ones")
	}
}

func TestReferences(t *testing.T) {
	texts["test.ref"] = "Update auf {version} für {site}"
	texts["test.inner"] = "Seite {name}"
	defer delete(texts, "test.ref")
	defer delete(texts, "test.inner")
	ref := Ref("test.ref", Params{"version": "6.5", "site": Ref("test.inner", Params{"name": "Alpha"})})
	if !IsRef(ref) || Render(ref) != "Update auf 6.5 für Seite Alpha" {
		t.Fatalf("ref %q renders %q", ref, Render(ref))
	}
	if Render("Plugin gelöscht.") != "Plugin gelöscht." || Render("@ nichts") != "@ nichts" || Render("@test.ref {kaputt") != "@test.ref {kaputt" {
		t.Fatal("plain texts must stay as they are")
	}
	if Ref("test.inner", nil) != "@test.inner" || Render("@test.inner") != "Seite {name}" {
		t.Fatal("reference without values")
	}
	out := RenderAll(map[string]any{"a": []any{Ref("test.inner", Params{"name": "B"})}, "n": 1.0}).(map[string]any)
	if out["a"].([]any)[0] != "Seite B" || out["n"] != 1.0 {
		t.Fatalf("RenderAll: %v", out)
	}
}

func TestListValues(t *testing.T) {
	texts["test.list"] = "Gefunden: {items}"
	texts["test.item"] = "Punkt {n}"
	defer delete(texts, "test.list")
	defer delete(texts, "test.item")
	ref := Ref("test.list", Params{"items": []string{Ref("test.item", Params{"n": 1}), "frei"}})
	if got := Render(ref); got != "Gefunden: Punkt 1, frei" {
		t.Fatalf("list value: %q", got)
	}
}
