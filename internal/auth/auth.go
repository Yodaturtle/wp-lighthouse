// Package auth contains password hashing, the permission model, rate limiting and the
// growing wait after failed sign-ins.
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"lighthouse/internal/lang"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"

	"lighthouse/internal/store"
)

// Argon2id parameters (OWASP baseline: 19 MiB memory, 2 iterations, 1 lane).
const (
	argonTime    = 2
	argonMemory  = 19 * 1024
	argonThreads = 1
	argonKeyLen  = 32
	// MinPasswordLength is enforced for local accounts.
	MinPasswordLength = 12
)

// HashPassword derives an Argon2id hash in the PHC string format.
func HashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s", argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

// VerifyPassword checks a password against a hash created by HashPassword.
func VerifyPassword(hash, password string) bool {
	parts := strings.Split(hash, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var memory, iterations uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &iterations, &threads); err != nil {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[4])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[5])
	if err1 != nil || err2 != nil {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, iterations, memory, threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// ValidatePassword applies the password rules for local accounts.
func ValidatePassword(password string) error {
	if len([]rune(password)) < MinPasswordLength {
		return errors.New(lang.Ref("errors.password_short", lang.Params{"min": MinPasswordLength}))
	}
	return nil
}

// Permission levels on a site group. A higher level includes the lower ones.
const (
	LevelNone   = 0
	LevelRead   = 1
	LevelUpdate = 2
	LevelManage = 3
)

// Grants is the effective permission set of a session.
type Grants struct {
	Sysadmin   bool           `json:"sysadmin"`
	Repository bool           `json:"repository"`
	All        int            `json:"all"`
	AllLogin   bool           `json:"all_login"`
	Groups     map[int64]int  `json:"groups"`
	Login      map[int64]bool `json:"login"`
	// Hidden holds the groups and sites the account has set aside for itself. It is read with
	// every request and never stored with the session.
	Hidden Hidden `json:"-"`
}

// Hidden lists what an account does not want to see: whole groups and single sites.
type Hidden struct {
	Groups map[int64]bool
	Sites  map[string]bool
}

// Any reports whether anything is hidden.
func (h Hidden) Any() bool { return len(h.Groups) > 0 || len(h.Sites) > 0 }

// Hides reports whether a site, given with its group, is hidden.
func (h Hidden) Hides(siteID string, groupID int64) bool { return h.Groups[groupID] || h.Sites[siteID] }

// AdminGrants returns the grants of a system administrator.
func AdminGrants() Grants {
	return Grants{Sysadmin: true, Repository: true, All: LevelManage, AllLogin: true}
}

// LocalGrants returns the grants of a local account: those stored for it, or those of a system
// administrator when nothing is stored.
func LocalGrants(rights string) Grants {
	if rights == "" {
		return AdminGrants()
	}
	g := Grants{}
	json.Unmarshal([]byte(rights), &g)
	g.Sysadmin = false // full rights are the empty value, never a stored flag
	if g.Groups == nil {
		g.Groups = map[int64]int{}
	}
	if g.Login == nil {
		g.Login = map[int64]bool{}
	}
	return g
}

// Level returns the permission level on a site group. A hidden group has none.
func (g Grants) Level(groupID int64) int {
	if g.Hidden.Groups[groupID] {
		return LevelNone
	}
	if g.Sysadmin {
		return LevelManage
	}
	return max(g.All, g.Groups[groupID])
}

// SiteLevel returns the permission level on a site: the one on its group, none when the site
// or its group is hidden.
func (g Grants) SiteLevel(siteID string, groupID int64) int {
	if g.Hidden.Sites[siteID] {
		return LevelNone
	}
	return g.Level(groupID)
}

// On returns the permission level on a site.
func (g Grants) On(site store.Site) int { return g.SiteLevel(site.ID, site.GroupID) }

// MaxLevel returns the highest permission level on any site group.
func (g Grants) MaxLevel() int {
	if g.Sysadmin {
		return LevelManage
	}
	level := g.All
	for _, l := range g.Groups {
		level = max(level, l)
	}
	return level
}

// CanLogin reports whether backend access to sites of the group is allowed.
func (g Grants) CanLogin(groupID int64) bool {
	if g.Hidden.Groups[groupID] {
		return false
	}
	return g.Sysadmin || g.AllLogin || g.Login[groupID]
}

// CanRepository reports whether packages may be uploaded and released.
func (g Grants) CanRepository() bool { return g.Sysadmin || g.Repository }

// Any reports whether the grants allow anything at all.
func (g Grants) Any() bool {
	return g.Sysadmin || g.Repository || g.All > 0 || g.AllLogin || len(g.Groups) > 0 || len(g.Login) > 0
}

// ComputeGrants derives grants from the groups and roles of a sign-in. Rights of several
// matching mappings add up; accounts without a matching mapping end up with no rights at all.
func ComputeGrants(claims []Claim, mappings []store.RoleMapping) Grants {
	return GrantsOf(MatchMappings(claims, mappings))
}

// GrantsOf adds up the rights of the given mappings.
func GrantsOf(matched []store.RoleMapping) Grants {
	g := Grants{Groups: map[int64]int{}, Login: map[int64]bool{}}
	level := map[string]int{"read": LevelRead, "update": LevelUpdate, "manage": LevelManage}
	for _, m := range matched {
		switch m.Right {
		case "sysadmin":
			g.Sysadmin = true
		case "repository":
			g.Repository = true
		case "login":
			if m.GroupID == nil {
				g.AllLogin = true
			} else {
				g.Login[*m.GroupID] = true
			}
		default:
			if m.GroupID == nil {
				g.All = max(g.All, level[m.Right])
			} else {
				g.Groups[*m.GroupID] = max(g.Groups[*m.GroupID], level[m.Right])
			}
		}
	}
	return g
}

// Limiter is a small in-memory sliding window rate limiter.
type Limiter struct {
	mu     sync.Mutex
	hits   map[string][]time.Time
	limit  int
	window time.Duration
}

// NewLimiter allows limit events per window for each key.
func NewLimiter(limit int, window time.Duration) *Limiter {
	return &Limiter{hits: map[string][]time.Time{}, limit: limit, window: window}
}

// Allow records an event and reports whether it is within the limit.
func (l *Limiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := time.Now().Add(-l.window)
	kept := l.hits[key][:0]
	for _, t := range l.hits[key] {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= l.limit {
		l.hits[key] = kept
		return false
	}
	l.hits[key] = append(kept, time.Now())
	if len(l.hits) > 10000 { // bound memory under address spraying
		for k, v := range l.hits {
			if len(v) == 0 || v[len(v)-1].Before(cutoff) {
				delete(l.hits, k)
			}
		}
	}
	return true
}

// Reset clears the counter of a key, for example after a successful sign-in.
func (l *Limiter) Reset(key string) {
	l.mu.Lock()
	delete(l.hits, key)
	l.mu.Unlock()
}
