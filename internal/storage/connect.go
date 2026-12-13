package storage

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/oauth2"
)

// HostKey reads the key an SFTP server offers, without signing in: it is shown and pinned.
func HostKey(ctx context.Context, host string, port int) (string, string, error) {
	if port <= 0 {
		port = 22
	}
	var found ssh.PublicKey
	cfg := &ssh.ClientConfig{
		User: "lighthouse-hostkey",
		Auth: []ssh.AuthMethod{},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			found = key
			return errors.New("host key read")
		},
		Timeout: 15 * time.Second,
	}
	d := net.Dialer{Timeout: 15 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return "", "", err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(20 * time.Second))
	_, _, _, err = ssh.NewClientConn(conn, host, cfg)
	if found == nil {
		if err == nil {
			err = errors.New("no host key")
		}
		return "", "", err
	}
	line := found.Type() + " " + base64.StdEncoding.EncodeToString(found.Marshal())
	return line, ssh.FingerprintSHA256(found), nil
}

// Fingerprint gives the SHA-256 fingerprint of a pinned host key.
func Fingerprint(hostKey string) string {
	parts := strings.Fields(hostKey)
	if len(parts) != 2 {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	key, err := ssh.ParsePublicKey(raw)
	if err != nil {
		return ""
	}
	return ssh.FingerprintSHA256(key)
}

// Endpoints of the providers; tests replace them.
var (
	GoogleAuthURL     = "https://accounts.google.com/o/oauth2/auth"
	GoogleTokenURL    = "https://oauth2.googleapis.com/token"
	DropboxAuthURL    = "https://www.dropbox.com/oauth2/authorize"
	DropboxTokenURL   = "https://api.dropboxapi.com/oauth2/token"
	MicrosoftLoginURL = "https://login.microsoftonline.com"
	GraphURL          = "https://graph.microsoft.com/v1.0"
)

// OAuthConfig is the configuration for signing in to the account of a storage.
func OAuthConfig(c Config, clientSecret, redirect string) (*oauth2.Config, []oauth2.AuthCodeOption, error) {
	cfg := &oauth2.Config{ClientID: c.ClientID, ClientSecret: clientSecret, RedirectURL: redirect}
	var opts []oauth2.AuthCodeOption
	switch c.Kind {
	case Drive:
		cfg.Endpoint = oauth2.Endpoint{AuthURL: GoogleAuthURL, TokenURL: GoogleTokenURL}
		// Only the files this application creates are reachable.
		cfg.Scopes = []string{"https://www.googleapis.com/auth/drive.file"}
		opts = append(opts, oauth2.AccessTypeOffline, oauth2.SetAuthURLParam("prompt", "consent"))
	case Dropbox:
		cfg.Endpoint = oauth2.Endpoint{AuthURL: DropboxAuthURL, TokenURL: DropboxTokenURL}
		cfg.Scopes = []string{"account_info.read", "files.metadata.read", "files.metadata.write", "files.content.read", "files.content.write"}
		opts = append(opts, oauth2.SetAuthURLParam("token_access_type", "offline"))
	case OneDrive:
		tenant := c.Tenant
		if tenant == "" {
			tenant = "common"
		}
		if strings.ContainsAny(tenant, "/?#") {
			return nil, nil, ErrConfig
		}
		cfg.Endpoint = oauth2.Endpoint{AuthURL: MicrosoftLoginURL + "/" + tenant + "/oauth2/v2.0/authorize", TokenURL: MicrosoftLoginURL + "/" + tenant + "/oauth2/v2.0/token"}
		cfg.Scopes = []string{"Files.ReadWrite", "Files.ReadWrite.All", "Sites.Read.All", "offline_access"}
	default:
		return nil, nil, ErrConfig
	}
	return cfg, opts, nil
}

// TokenJSON is a token in the form the backends keep it.
func TokenJSON(t *oauth2.Token) (string, error) {
	data, err := json.Marshal(t)
	return string(data), err
}

// OneDriveDrive finds the drive of the signed-in account, or of a SharePoint site when its
// address is given (https://tenant.sharepoint.com/sites/name).
func OneDriveDrive(ctx context.Context, client *http.Client, site string) (string, string, error) {
	target := GraphURL + "/me/drive"
	if site != "" {
		u := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(site), "https://"), "http://")
		host, rest, _ := strings.Cut(u, "/")
		if host == "" || !strings.HasSuffix(host, ".sharepoint.com") || strings.ContainsAny(host, "?#:") {
			return "", "", ErrConfig
		}
		target = GraphURL + "/sites/" + host + ":/" + strings.Trim(rest, "/") + ":/drive"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", "", err
	}
	res, err := client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("drive: HTTP %d", res.StatusCode)
	}
	var out struct {
		ID        string `json:"id"`
		DriveType string `json:"driveType"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out); err != nil || out.ID == "" {
		return "", "", errors.New("drive: no answer")
	}
	return out.ID, out.DriveType, nil
}
