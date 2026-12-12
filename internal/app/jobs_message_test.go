package app

import (
	"testing"

	"lighthouse/internal/lang"
)

// Connectors before 0.28 report an installation over an existing plugin as "previously
// present". The message is turned into what happened; everything else stays as it came.
func TestInstallMessage(t *testing.T) {
	cases := []struct {
		text, previous, want string
	}{
		{"Version 0.27.0 installiert (vorher vorhanden).", "0.26.0", "Von 0.26.0 auf 0.27.0 aktualisiert."},
		{"Version 0.27.0 installed (previously present).", "0.26.0", "Von 0.26.0 auf 0.27.0 aktualisiert."},
		{"Version 2.0 installiert (vorher vorhanden) und aktiviert.", "1.9", "Von 1.9 auf 2.0 aktualisiert und aktiviert."},
		{"Version 2.0 installiert (vorher vorhanden).", "2.0", "Version 2.0 erneut installiert."},
		{"Version 2.0 installed (previously present) and activated.", "2.0", "Version 2.0 erneut installiert und aktiviert."},
		{"Version 2.0 installiert (vorher vorhanden).", "", "Version 2.0 installiert."},
		{"Version 2.0 installiert (vorher vorhanden). Die Seite konnte sich nicht selbst prüfen.", "1.0", "Von 1.0 auf 2.0 aktualisiert. Die Seite konnte sich nicht selbst prüfen."},
		{"Von 1.0 auf 2.0 aktualisiert.", "1.0", "Von 1.0 auf 2.0 aktualisiert."},
		{"Version 2.0 installiert.", "", "Version 2.0 installiert."},
		{"Erledigt.", "1.0", "Erledigt."},
	}
	for _, c := range cases {
		if got := lang.Render(installMessage(c.text, c.previous)); got != c.want {
			t.Errorf("installMessage(%q, %q) = %q, want %q", c.text, c.previous, got, c.want)
		}
	}
}
