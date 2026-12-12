package privacy

import (
	"time"

	"lighthouse/internal/lang"
	"lighthouse/internal/pdfdoc"
	rp "lighthouse/internal/privacyreport"
)

// Build puts the report of this application together in the structure "privacy-report/1":
// the categories for the settings in force, the flags that follow from them and the notices.
// schema is the database as it is; a column the register does not know shows up among the
// notices instead of being passed over.
func Build(application, version, installation string, created time.Time, v Values, schema map[string][]string) rp.Report {
	missing, _ := Unclassified(schema)
	return rp.Finish(rp.Report{
		Application: application, Kind: "application", Version: version, Installation: installation,
		Created: created.Format(time.RFC3339), Scope: lang.T("privacy.scope", nil), Categories: Categories(v),
	}, Labels("operator"), missing)
}

// Markdown renders a report with the labels of the language pack.
func Markdown(r rp.Report, loc *time.Location) string { return rp.Markdown(r, Labels, loc) }

// Document lays a report out as a PDF document.
func Document(r rp.Report, loc *time.Location) pdfdoc.Document {
	return rp.Document(r, Labels, loc, lang.T("privacy.pdf_page", nil))
}
