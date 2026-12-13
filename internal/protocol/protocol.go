// Package protocol defines the wire format between Lighthouse and the connector.
//
// Every message is a JSON body accompanied by a detached Ed25519 signature over
// the exact body bytes in the X-Lighthouse-Signature header. Lighthouse signs
// commands with the instance key, the connector signs answers and reports with
// the site key. Rekey messages are signed with the offline recovery key.
package protocol

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"
)

const (
	// Version is the protocol version understood by this build.
	Version = 1
	// SignatureHeader carries the detached signature of the request or response body.
	SignatureHeader = "X-Lighthouse-Signature"
	// CommandLifetime is how long a signed command stays valid.
	CommandLifetime = 90 * time.Second
	// MaxClockSkew is tolerated between Lighthouse and a site.
	MaxClockSkew = 120 * time.Second
)

// Capabilities of Lighthouse on a site. They are stored on the site; Lighthouse sets them with
// the pairing package and later with the command caps.set, unless the site locked them.
const (
	CapInventory = "inventory"
	CapUpdates   = "updates"
	CapPlugins   = "plugins"
	CapLogin     = "login"
	CapSettings  = "settings"
	CapContent   = "content"
	CapUsers     = "users"
	CapEmbed     = "embed"
	CapLoginTech = "login_tech"
	CapStaging   = "staging"
	// CapFiles lets an instance read, change and delete the files of the WordPress folder.
	CapFiles = "files"
	// CapBackup lets an instance fetch the database and the files of a site as a backup.
	CapBackup = "backup"
	// CapRestore lets an instance replace the database and the files of a site by a backup.
	CapRestore = "restore"
	// CapActivity lets an instance read the activity log of the site (connector 1.5.0).
	CapActivity = "activity"
)

// AllCapabilities lists every known capability in display order.
var AllCapabilities = []string{CapInventory, CapUpdates, CapPlugins, CapLogin, CapLoginTech, CapSettings, CapContent, CapUsers, CapEmbed, CapStaging, CapFiles, CapBackup, CapRestore, CapActivity}

// Command is the signed envelope sent from Lighthouse to a site.
type Command struct {
	V        int            `json:"v"`
	Instance string         `json:"instance"`
	Site     string         `json:"site"`
	Cmd      string         `json:"cmd"`
	Args     map[string]any `json:"args"`
	Actor    string         `json:"actor"`
	Iat      int64          `json:"iat"`
	Exp      int64          `json:"exp"`
	Nonce    string         `json:"nonce"`
}

// Response is the signed answer of a site.
type Response struct {
	V     int             `json:"v"`
	Site  string          `json:"site"`
	Nonce string          `json:"nonce"`
	OK    bool            `json:"ok"`
	Code  string          `json:"code,omitempty"`
	Error string          `json:"error,omitempty"`
	Time  int64           `json:"time"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// SiteMessage is a signed message initiated by a site (heartbeat, download request).
type SiteMessage struct {
	V     int             `json:"v"`
	Site  string          `json:"site"`
	Type  string          `json:"type"`
	Iat   int64           `json:"iat"`
	Nonce string          `json:"nonce"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// PairingPackage is handed to the connector once to establish trust.
// It contains no secret of the site; the one-time code expires quickly.
type PairingPackage struct {
	V              int      `json:"v"`
	URL            string   `json:"url"`
	Instance       string   `json:"instance"`
	InstanceName   string   `json:"instance_name"`
	InstanceKey    string   `json:"instance_key"`
	RecoveryKey    string   `json:"recovery_key"`
	Site           string   `json:"site"`
	Code           string   `json:"code"`
	Exp            int64    `json:"exp"`
	Capabilities   []string `json:"capabilities"`
	HideTechUser   bool     `json:"hide_tech_user"`
	TechUserActive bool     `json:"tech_user"`
	// Mode is "pull" when the site asks Lighthouse for work instead of being called.
	Mode string `json:"mode,omitempty"`
	// Presets are settings of the connector the site takes over when it pairs: field key => value.
	Presets map[string]any `json:"presets,omitempty"`
}

// Encode serialises a pairing package into the text block shown to the administrator.
func (p PairingPackage) Encode() string {
	raw, _ := json.Marshal(p)
	return "LHPAIR1." + base64.RawURLEncoding.EncodeToString(raw)
}

// PairRequest is sent by the connector to complete pairing.
type PairRequest struct {
	Site             string `json:"site"`
	Code             string `json:"code"`
	SiteKey          string `json:"site_key"`
	SiteURL          string `json:"site_url"`
	Endpoint         string `json:"endpoint"`
	ConnectorVersion string `json:"connector_version"`
}

// PackageManifest is the canonical byte string signed for every repository package.
func PackageManifest(slug, version, sha256hex string, size int64) []byte {
	return []byte(fmt.Sprintf("lighthouse-package-v1\n%s\n%s\n%s\n%d", slug, version, sha256hex, size))
}

// ThemeManifest is what the instance key signs for a theme package. It differs from the
// manifest of a plugin, so a signed plugin package is never accepted as a theme, nor the reverse.
func ThemeManifest(slug, version, sha256hex string, size int64) []byte {
	return []byte(fmt.Sprintf("lighthouse-theme-v1\n%s\n%s\n%s\n%d", slug, version, sha256hex, size))
}

// Manifest returns the manifest of a package of the given kind ("plugin" or "theme").
func Manifest(kind, slug, version, sha256hex string, size int64) []byte {
	if kind == "theme" {
		return ThemeManifest(slug, version, sha256hex, size)
	}
	return PackageManifest(slug, version, sha256hex, size)
}
