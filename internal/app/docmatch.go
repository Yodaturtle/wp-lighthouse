package app

import (
	"path/filepath"
	"regexp"
	"strings"

	"lighthouse/internal/store"
)

// A new edition of a document usually keeps its name except for a number: "Manual-1.2.md" becomes
// "Manual-1.3.md", "2026-01 Report.pdf" becomes "2026-02 Report.pdf". Names that agree apart from
// their numbers follow the same pattern.

var (
	docCopyMark = regexp.MustCompile(`\s*\(\d+\)$`)                                        // "name (1)", as browsers name a second download
	docNumber   = regexp.MustCompile(`(^|[^\p{L}\p{N}])v?\d+([._-]\d+)*([^\p{L}\p{N}]|$)`) // a number that stands alone, also "v1.2.3"
	docEdge     = regexp.MustCompile(`^\d[\d._-]*|[\d._-]*\d$`)                            // a number written onto the first or last word
	docSpacers  = regexp.MustCompile(`[^\p{L}\p{N}]+`)
)

// docPattern is what stays of a file name without its numbers; empty when nothing but numbers is
// left, as such a name says nothing about where it belongs.
func docPattern(name string) string {
	name = strings.ToLower(cleanFileName(name))
	ext := filepath.Ext(name)
	base := docCopyMark.ReplaceAllString(strings.TrimSuffix(name, ext), "")
	for range 8 { // neighbouring numbers share the character between them
		next := docNumber.ReplaceAllString(base, "$1 $3")
		if next == base {
			break
		}
		base = next
	}
	base = docEdge.ReplaceAllString(strings.TrimSpace(base), "")
	base = strings.TrimSpace(docSpacers.ReplaceAllString(base, " "))
	if base == "" {
		return ""
	}
	if ext == ".markdown" {
		ext = ".md"
	}
	return base + ext
}

// DocMatch is a stored document a new file may be the next edition of.
type DocMatch struct {
	DocID    int64  `json:"doc_id"`
	PluginID int64  `json:"plugin_id"`
	Plugin   string `json:"plugin"`
	Filename string `json:"filename"`
}

// DocProposal says where a file seems to belong. With documents of one plugin only, PluginID names
// it and Replaces the newest of them; otherwise somebody has to choose.
type DocProposal struct {
	File string `json:"file"`
	// Accepted: the kind of file can be stored as a document.
	Accepted bool       `json:"accepted"`
	Matches  []DocMatch `json:"matches"`
	PluginID int64      `json:"plugin_id"`
	Replaces int64      `json:"replaces"`
}

// ProposeDocs compares file names with the documents of the repository. pluginID limits the
// comparison to one plugin; archived plugins take no part.
func (a *App) ProposeDocs(names []string, pluginID int64) ([]DocProposal, error) {
	plugins, err := a.Store.Plugins()
	if err != nil {
		return nil, err
	}
	titles := map[int64]string{}
	for _, p := range plugins {
		if p.ArchivedAt == 0 && (pluginID == 0 || p.ID == pluginID) {
			titles[p.ID] = p.Name
		}
	}
	docs, err := a.Store.AllPluginDocs()
	if err != nil {
		return nil, err
	}
	out := make([]DocProposal, 0, len(names))
	for _, name := range names {
		_, known := docTypes[strings.ToLower(filepath.Ext(cleanFileName(name)))]
		out = append(out, proposeDoc(name, known, docs, titles, pluginID))
	}
	return out, nil
}

// proposeDoc finds the documents, newest first, a file may follow. The same name goes before a
// name that only follows the same pattern.
func proposeDoc(name string, accepted bool, docs []store.PluginDoc, plugins map[int64]string, pluginID int64) DocProposal {
	p := DocProposal{File: name, Accepted: accepted, Matches: []DocMatch{}, PluginID: pluginID}
	if !accepted {
		return p
	}
	clean, pattern := strings.ToLower(cleanFileName(name)), docPattern(name)
	var same, alike []DocMatch
	for _, d := range docs {
		plugin, ok := plugins[d.PluginID]
		if !ok {
			continue
		}
		m := DocMatch{DocID: d.ID, PluginID: d.PluginID, Plugin: plugin, Filename: d.Filename}
		if strings.ToLower(d.Filename) == clean {
			same = append(same, m)
		} else if pattern != "" && docPattern(d.Filename) == pattern {
			alike = append(alike, m)
		}
	}
	p.Matches = append(append(p.Matches, same...), alike...)
	chosen := same
	if len(chosen) == 0 {
		chosen = alike
	}
	for i, m := range chosen {
		if i > 0 && m.PluginID != chosen[0].PluginID {
			return p // a readme.md of several plugins: nobody can tell whose it is
		}
	}
	if len(chosen) > 0 {
		p.PluginID, p.Replaces = chosen[0].PluginID, chosen[0].DocID
	}
	return p
}
