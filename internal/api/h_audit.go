package api

import (
	"strconv"
	"strings"
	"time"

	"lighthouse/internal/store"
)

func (s *Server) audit(c *reqCtx) (any, error) {
	q := c.r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	entries, total, err := s.app.Store.AuditQuery(auditFilter(c), limit, offset)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"entries": entries, "total": total}
	if q.Get("facets") == "1" {
		actors, areas, err := s.app.Store.AuditFacets()
		if err != nil {
			return nil, err
		}
		out["actors"], out["areas"] = actors, areas
	}
	return out, nil
}

// auditFilter reads the filters of the log from the query: q, actor and area (each may repeat)
// and days.
func auditFilter(c *reqCtx) store.AuditFilter {
	q := c.r.URL.Query()
	f := store.AuditFilter{Search: q.Get("q"), Actors: queryList(q["actor"], 200), Areas: queryList(q["area"], 40)}
	if days, _ := strconv.Atoi(q.Get("days")); days > 0 && days <= 3650 {
		f.Since = time.Now().Add(-time.Duration(days) * 24 * time.Hour).Unix()
	}
	return f
}

// queryList takes the non-empty values of a repeated query parameter, each cut to n bytes, at
// most 50 of them.
func queryList(values []string, n int) []string {
	var out []string
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" && len(out) < 50 {
			out = append(out, truncateParam(v, n))
		}
	}
	return out
}

func truncateParam(v string, n int) string {
	if len(v) > n {
		return v[:n]
	}
	return v
}
