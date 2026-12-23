package api

import (
	"encoding/json"
	"lighthouse/internal/lang"
	"net/http"
	"strings"
	"time"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/store"
)

func (s *Server) directory(c *reqCtx) (any, error) {
	maxAge := time.Minute
	if c.r.URL.Query().Get("refresh") == "1" {
		maxAge = 0
	}
	dir, err := s.app.Directory(c.r.Context(), maxAge)
	if err != nil {
		return nil, err
	}
	return dir, nil
}

func (s *Server) mappings(c *reqCtx) (any, error) {
	list, err := s.app.Store.RoleMappings()
	if err != nil {
		return nil, err
	}
	suggestions := []string{}
	json.Unmarshal([]byte(s.app.Store.Setting("seen_claims", "[]")), &suggestions)
	return map[string]any{"mappings": list, "suggestions": suggestions}, nil
}

func (s *Server) mappingCreate(c *reqCtx) (any, error) {
	var in store.RoleMapping
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	in.ClaimValue, in.KCMissing = strings.TrimSpace(in.ClaimValue), false
	in.KCID = strings.TrimSpace(in.KCID)
	switch in.KCType {
	case "", auth.ClaimGroup, auth.ClaimRealmRole, auth.ClaimClientRole, auth.ClaimAppRole:
	default:
		return nil, app.Invalid("errors.mapping_kind_unknown")
	}
	if in.Source == "directory" {
		// Picked from the directory: bound to the id, the name comes from there.
		e, err := s.app.DirectoryEntry(c.r.Context(), in.KCType, in.KCID)
		if err != nil {
			return nil, err
		}
		in.ClaimValue = e.Name
	} else {
		// Typed in: by name, or by id where the provider puts ids into the token.
		in.Source = "manual"
		if in.KCType == "" {
			in.KCID = ""
		}
		if in.ClaimValue == "" {
			in.ClaimValue = in.KCID
		}
	}
	if in.ClaimValue == "" || len(in.ClaimValue) > 500 || len(in.KCID) > 200 {
		return nil, app.Invalid("errors.mapping_value_missing")
	}
	if in.KCType != auth.ClaimGroup && !(in.KCType == "" && strings.HasPrefix(in.ClaimValue, "/")) {
		in.IncludeChildren = false
	}
	switch in.Right {
	case "sysadmin", "repository":
		in.GroupID = nil
	case "read", "update", "manage", "login":
	default:
		return nil, app.Invalid("errors.right_unknown")
	}
	if err := s.app.Store.AddRoleMapping(in); err != nil {
		return nil, app.Invalid("errors.group_missing")
	}
	s.app.Store.Audit(c.actor(), c.ip, "mapping.create", in.ClaimValue, lang.Ref("auditlog.mapping_right", lang.Params{"right": in.Right}))
	return nil, nil
}

func (s *Server) mappingDelete(c *reqCtx) (any, error) {
	id, err := c.pathInt("id")
	if err != nil {
		return nil, err
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "mapping.delete", "", "@auditlog.mapping_delete")
	if err := s.app.Store.DeleteRoleMapping(id); err != nil {
		return nil, err
	}
	// Central accounts carry their rights in the session. A right that is taken away must not
	// last until those sessions run out: they end now, the accounts sign in again.
	s.app.Store.EndLinkedSessionsExcept(c.sess.Ref)
	return nil, nil
}

func (s *Server) userUpdate(c *reqCtx) (any, error) {
	id, err := c.pathInt("id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Disabled *bool   `json:"disabled"`
		Email    *string `json:"email"`
		// FactorExempt: the account may do without a second factor where one is required.
		FactorExempt *bool `json:"factor_exempt"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	user, err := s.app.Store.User(id)
	if err != nil {
		return nil, err
	}
	// The address of a local account: with it the account signs in as its own WordPress user.
	// Central accounts bring theirs from the identity provider.
	if in.Email != nil {
		if user.Kind != "local" {
			return nil, app.Invalid("errors.email_central_account")
		}
		// The address decides which WordPress account the person becomes on a site.
		if err := s.requireStepUp(c); err != nil {
			return nil, err
		}
		email := strings.ToLower(strings.TrimSpace(*in.Email))
		if email != "" && (len(email) > 200 || strings.Count(email, "@") != 1 || strings.ContainsAny(email, " <>,;\"'")) {
			return nil, app.Invalid("errors.email_invalid")
		}
		if err := s.app.Store.SetUserEmail(id, email); err != nil {
			return nil, err
		}
		s.app.Store.Audit(c.actor(), c.ip, "user.update", user.Username, lang.Ref("auditlog.user_email", lang.Params{"email": email}))
	}
	// Who may sign in with a password alone is a way into the instance: it takes a fresh sign-in.
	if in.FactorExempt != nil && *in.FactorExempt != user.FactorExempt {
		if user.Kind != "local" {
			return nil, app.Invalid("errors.central_account_managed")
		}
		if err := s.requireFreshAuth(c); err != nil {
			return nil, err
		}
		if err := s.app.Store.SetUserFactorExempt(id, *in.FactorExempt); err != nil {
			return nil, err
		}
		s.app.Store.Audit(c.actor(), c.ip, "user.factor_exempt", user.Username, map[bool]string{true: "@auditlog.user_factor_exempt_on", false: "@auditlog.user_factor_exempt_off"}[*in.FactorExempt])
	}
	if in.Disabled == nil {
		return nil, nil
	}
	if id == c.user.ID {
		return nil, app.Invalid("errors.own_account_lock")
	}
	if *in.Disabled && user.Kind == "local" && user.Rights == "" {
		if n, _ := s.app.Store.LocalAdmins(user.ID); n == 0 {
			return nil, app.Fail(http.StatusConflict, "LAST_ADMIN", "errors.emergency_account_kept")
		}
	}
	s.app.Store.Audit(c.actor(), c.ip, "user.update", user.Username, map[bool]string{true: "@auditlog.user_locked", false: "@auditlog.user_unlocked"}[*in.Disabled])
	return nil, s.app.Store.SetUserDisabled(id, *in.Disabled)
}

func (s *Server) userDelete(c *reqCtx) (any, error) {
	id, err := c.pathInt("id")
	if err != nil {
		return nil, err
	}
	if id == c.user.ID {
		return nil, app.Invalid("errors.own_account_delete")
	}
	user, err := s.app.Store.User(id)
	if err != nil {
		return nil, err
	}
	if user.Kind == "local" {
		if n, _ := s.app.Store.LocalAdmins(user.ID); n == 0 && user.Rights == "" {
			return nil, app.Fail(http.StatusConflict, "LAST_ADMIN", "errors.last_emergency_account")
		}
	}
	s.app.Store.Audit(c.actor(), c.ip, "user.delete", user.Username, "@auditlog.user_delete")
	return nil, s.app.Store.DeleteUser(id)
}
