package pdfdoc

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestWrite(t *testing.T) {
	long := strings.Repeat("Ein langer Wert mit Umlauten äöüß und „Anführungszeichen“ – ", 120)
	d := Document{
		Title:     "Datenschutzbericht",
		Author:    "WP Lighthouse",
		Created:   time.Date(2026, 11, 27, 18, 0, 0, 0, time.UTC),
		Facts:     []Pair{{"Anwendung", "WP Lighthouse"}, {"Version", "0.50.0"}},
		PageLabel: "Seite %d von %s",
	}
	for i := 0; i < 30; i++ {
		d.Sections = append(d.Sections, Section{Title: "Abschnitt", Level: 1 + i%2, Blocks: []Block{
			{Text: "Ein Absatz.\twith tab\x00and control"},
			{Pairs: []Pair{{"Betroffene", "Administratoren"}, {"Datenfelder", long}, {"Leer", ""}}},
			{Table: &Table{Columns: []string{"Name", "Wert"}, Rows: [][]string{{"a", long[:300]}, {"b"}}}},
		}})
	}
	var b bytes.Buffer
	if err := Write(&b, d); err != nil {
		t.Fatal(err)
	}
	out := b.Bytes()
	if !bytes.HasPrefix(out, []byte("%PDF-")) || !bytes.Contains(out, []byte("%%EOF")) {
		t.Fatal("not a PDF")
	}
	if b.Len() > 2<<20 {
		t.Fatalf("PDF too large: %d bytes", b.Len())
	}
	if !bytes.Contains(out, []byte("/Count ")) {
		t.Fatal("no pages")
	}
}

func TestWriteEmpty(t *testing.T) {
	var b bytes.Buffer
	if err := Write(&b, Document{Title: "Leer"}); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(b.Bytes(), []byte("%PDF-")) {
		t.Fatal("not a PDF")
	}
}
