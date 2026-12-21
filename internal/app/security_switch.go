package app

import (
	"lighthouse/internal/store"
)

// The security check and the matching against vulnerability reports can be switched off for the
// whole instance, for a site group and for a site. Off at any of these levels means off for the
// site. The matching needs the check: without the check there is no matching either.
const (
	settingSecurityOn = "security_on"
	settingVulnsOn    = "vulns_on"
)

// SecuritySwitches are the two switches of one level.
type SecuritySwitches struct {
	Security bool `json:"security"`
	Vulns    bool `json:"vulnerabilities"`
}

// InstanceSecurity returns the switches of the instance.
func (a *App) InstanceSecurity() SecuritySwitches {
	return SecuritySwitches{
		Security: a.Store.Setting(settingSecurityOn, "1") != "0",
		Vulns:    a.Store.Setting(settingVulnsOn, "1") != "0",
	}
}

// SecurityEnabled reports whether the security check runs at all in this instance.
func (a *App) SecurityEnabled() bool { return a.InstanceSecurity().Security }

// VulnsEnabled reports whether this instance matches against vulnerability reports at all.
func (a *App) VulnsEnabled() bool {
	s := a.InstanceSecurity()
	return s.Security && s.Vulns
}

// SetInstanceSecurity stores the switches of the instance and evaluates its sites again.
func (a *App) SetInstanceSecurity(in SecuritySwitches) error {
	if err := a.Store.SetSetting(settingSecurityOn, boolFlag(in.Security)); err != nil {
		return err
	}
	if err := a.Store.SetSetting(settingVulnsOn, boolFlag(in.Vulns)); err != nil {
		return err
	}
	a.recomputeOwnSites(true)
	return nil
}

// SetGroupSecurity stores the switches of a site group and evaluates its sites again.
func (a *App) SetGroupSecurity(groupID int64, in SecuritySwitches) error {
	if err := a.Store.SetGroupSecurity(groupID, in.Security, in.Vulns); err != nil {
		return err
	}
	if sites, err := a.Store.Sites(); err == nil {
		for _, s := range sites {
			if s.GroupID == groupID && s.RemoteID == 0 {
				a.RecomputeSecurity(s.ID, true)
			}
		}
	}
	return nil
}

// SetSiteSecurity stores the switches of a site and evaluates it again.
func (a *App) SetSiteSecurity(site store.Site, in SecuritySwitches) error {
	if err := a.Store.SetSiteSecurity(site.ID, in.Security, in.Vulns); err != nil {
		return err
	}
	a.RecomputeSecurity(site.ID, true)
	return nil
}

// SecurityOn reports whether the security check runs for a site. A site of a coupled instance
// is checked there; here only the switch of this instance applies to it.
func (a *App) SecurityOn(site store.Site) bool {
	if !a.SecurityEnabled() {
		return false
	}
	if site.RemoteID != 0 {
		return true
	}
	return site.SecurityOn && site.GroupSecurityOn
}

// VulnsOn reports whether a site is matched against vulnerability reports.
func (a *App) VulnsOn(site store.Site) bool {
	if !a.SecurityOn(site) || !a.InstanceSecurity().Vulns {
		return false
	}
	if site.RemoteID != 0 {
		return true
	}
	return site.VulnsOn && site.GroupVulnsOn
}

// SiteSecurityState tells what runs for a site and, for what does not, the level that switched
// it off: "instance", "group" or "site".
type SiteSecurityState struct {
	Security    bool   `json:"security"`
	Vulns       bool   `json:"vulnerabilities"`
	SecurityOff string `json:"security_off,omitempty"`
	VulnsOff    string `json:"vulnerabilities_off,omitempty"`
	// Own: the switches of the site itself.
	Own SecuritySwitches `json:"own"`
}

// SecurityStateOf returns what runs for a site and why something does not.
func (a *App) SecurityStateOf(site store.Site) SiteSecurityState {
	inst := a.InstanceSecurity()
	st := SiteSecurityState{Security: a.SecurityOn(site), Vulns: a.VulnsOn(site), Own: SecuritySwitches{Security: site.SecurityOn, Vulns: site.VulnsOn}}
	level := func(instance, group, own bool) string {
		switch {
		case !instance:
			return "instance"
		case site.RemoteID == 0 && !group:
			return "group"
		case site.RemoteID == 0 && !own:
			return "site"
		}
		return ""
	}
	st.SecurityOff = level(inst.Security, site.GroupSecurityOn, site.SecurityOn)
	if st.SecurityOff == "" {
		st.VulnsOff = level(inst.Vulns, site.GroupVulnsOn, site.VulnsOn)
	} else {
		st.VulnsOff = st.SecurityOff
	}
	return st
}
