// Package storage connects remote storages – WebDAV and Nextcloud, SFTP, S3, Google Drive,
// Dropbox, OneDrive and SharePoint – as backends for objstore, through the backends of rclone.
// Nothing is read from or written to a configuration file of rclone; the configuration comes
// in full from the caller, and a renewed access token is handed back to it.
package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	_ "github.com/rclone/rclone/backend/drive"
	_ "github.com/rclone/rclone/backend/dropbox"
	_ "github.com/rclone/rclone/backend/onedrive"
	_ "github.com/rclone/rclone/backend/s3"
	_ "github.com/rclone/rclone/backend/sftp"
	_ "github.com/rclone/rclone/backend/webdav"
	rfs "github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/config/configmap"
	"github.com/rclone/rclone/fs/config/obscure"
	"github.com/rclone/rclone/fs/operations"
	"github.com/rclone/rclone/fs/walk"

	"lighthouse/internal/objstore"
)

// The kinds of storage.
const (
	WebDAV   = "webdav"
	SFTP     = "sftp"
	S3       = "s3"
	Drive    = "drive"
	Dropbox  = "dropbox"
	OneDrive = "onedrive"
	// Gateway: files kept by a gateway of Lighthouse; it is connected by the application.
	Gateway = "gateway"
)

// Kinds lists the kinds of storage in the order they are offered.
var Kinds = []string{WebDAV, SFTP, S3, Drive, Dropbox, OneDrive, Gateway}

// OAuth tells whether a kind of storage is connected through an account of a provider.
func OAuth(kind string) bool { return kind == Drive || kind == Dropbox || kind == OneDrive }

// Config is what describes a storage, apart from its secrets.
type Config struct {
	Kind string `json:"kind"`
	// Folder is the folder inside the storage that Lighthouse uses.
	Folder string `json:"folder"`
	// WebDAV
	URL    string `json:"url,omitempty"`
	Vendor string `json:"vendor,omitempty"` // nextcloud, owncloud, sharepoint, other
	// WebDAV and SFTP
	User string `json:"user,omitempty"`
	// SFTP
	Host    string `json:"host,omitempty"`
	Port    int    `json:"port,omitempty"`
	HostKey string `json:"host_key,omitempty"` // "<algorithm> <base64>"
	// S3
	Provider  string `json:"provider,omitempty"`
	Endpoint  string `json:"endpoint,omitempty"`
	Region    string `json:"region,omitempty"`
	Bucket    string `json:"bucket,omitempty"`
	AccessKey string `json:"access_key,omitempty"`
	// Google Drive, Dropbox, OneDrive
	ClientID string `json:"client_id,omitempty"`
	// OneDrive: the tenant of the account (empty: any), the SharePoint site whose library is
	// used (empty: the drive of the account), and the drive once it is known.
	Tenant    string `json:"tenant,omitempty"`
	Site      string `json:"site,omitempty"`
	DriveID   string `json:"drive_id,omitempty"`
	DriveType string `json:"drive_type,omitempty"`
	// Gateway: the gateway that keeps the files.
	GatewayID string `json:"gateway_id,omitempty"`
}

// Secrets are the parts of a storage that are kept sealed.
type Secrets struct {
	Password     string `json:"password,omitempty"`
	PrivateKey   string `json:"private_key,omitempty"`
	SecretKey    string `json:"secret_key,omitempty"`
	ClientSecret string `json:"client_secret,omitempty"`
	Token        string `json:"token,omitempty"`
}

// ErrConfig: the configuration of a storage is incomplete or invalid.
var ErrConfig = errors.New("storage: configuration incomplete")

var vendors = map[string]bool{"nextcloud": true, "owncloud": true, "sharepoint": true, "other": true}
var providers = map[string]bool{"AWS": true, "Minio": true, "Wasabi": true, "Cloudflare": true, "DigitalOcean": true, "IDrive": true, "Other": true}

// Check tells what is missing or wrong in a configuration; empty when it is usable.
func Check(c Config, s Secrets) string {
	folder := strings.Trim(c.Folder, "/")
	if folder != "" && !objstore.CleanName(folder) {
		return "folder"
	}
	switch c.Kind {
	case WebDAV:
		u, err := url.Parse(c.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
			return "url"
		}
		if !vendors[c.Vendor] {
			return "vendor"
		}
	case SFTP:
		if c.Host == "" || strings.ContainsAny(c.Host, "/@ :") || c.User == "" || c.Port < 0 || c.Port > 65535 {
			return "host"
		}
		if s.Password == "" && s.PrivateKey == "" {
			return "password"
		}
	case S3:
		if !providers[c.Provider] {
			return "provider"
		}
		if c.Bucket == "" || strings.ContainsAny(c.Bucket, "/ ") {
			return "bucket"
		}
		if c.AccessKey == "" || s.SecretKey == "" {
			return "access_key"
		}
		if c.Endpoint != "" {
			if u, err := url.Parse(c.Endpoint); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
				return "endpoint"
			}
		}
	case Drive, Dropbox, OneDrive:
		if c.ClientID == "" || s.ClientSecret == "" {
			return "client_id"
		}
	case Gateway:
		if c.GatewayID == "" {
			return "gateway"
		}
	default:
		return "kind"
	}
	return ""
}

// Hosts gives the host names a storage connects to, for checking where they lead.
func Hosts(c Config) []string {
	switch c.Kind {
	case WebDAV:
		if u, err := url.Parse(c.URL); err == nil {
			return []string{u.Hostname()}
		}
	case SFTP:
		return []string{c.Host}
	case S3:
		if c.Endpoint != "" {
			if u, err := url.Parse(c.Endpoint); err == nil {
				return []string{u.Hostname()}
			}
		}
	}
	return nil
}

// tokenSaver keeps the configuration of one connection and hands a renewed token back.
type tokenSaver struct {
	values configmap.Simple
	save   func(token string)
}

func (t *tokenSaver) Get(key string) (string, bool) {
	v, ok := t.values[key]
	return v, ok
}

func (t *tokenSaver) Set(key, value string) {
	t.values[key] = value
	if key == "token" && t.save != nil {
		t.save(value)
	}
}

// defaults gives the default values of the options of a backend.
type defaults struct{ options rfs.Options }

func (d defaults) Get(key string) (string, bool) {
	if opt := d.options.Get(key); opt != nil {
		return opt.String(), true
	}
	return "", false
}

// options turns a configuration into the options of the rclone backend and its root.
func options(c Config, s Secrets) (configmap.Simple, string, error) {
	if msg := Check(c, s); msg != "" {
		return nil, "", fmt.Errorf("%w: %s", ErrConfig, msg)
	}
	o := configmap.Simple{}
	folder := strings.Trim(c.Folder, "/")
	root := folder
	switch c.Kind {
	case WebDAV:
		o["url"], o["vendor"], o["user"] = c.URL, c.Vendor, c.User
		if s.Password != "" {
			o["pass"] = obscure.MustObscure(s.Password)
		}
	case SFTP:
		o["host"], o["user"] = c.Host, c.User
		if c.Port > 0 {
			o["port"] = strconv.Itoa(c.Port)
		}
		if s.Password != "" {
			o["pass"] = obscure.MustObscure(s.Password)
		}
		if s.PrivateKey != "" {
			o["key_pem"] = strings.ReplaceAll(strings.TrimSpace(s.PrivateKey), "\n", "\\n")
		}
		if c.HostKey == "" {
			return nil, "", fmt.Errorf("%w: host_key", ErrConfig)
		}
		// The key of the server is pinned; no command is run on the server.
		o["host_keys"] = c.HostKey
		o["shell_type"] = "none"
		o["disable_hashcheck"] = "true"
	case S3:
		o["provider"], o["access_key_id"], o["secret_access_key"] = c.Provider, c.AccessKey, s.SecretKey
		o["region"], o["endpoint"] = c.Region, c.Endpoint
		o["no_check_bucket"] = "true"
		if c.Provider == "Other" || c.Provider == "Minio" {
			o["force_path_style"] = "true"
		}
		root = path.Join(c.Bucket, folder)
	case Drive:
		o["client_id"], o["client_secret"], o["token"] = c.ClientID, s.ClientSecret, s.Token
		o["scope"] = "drive.file"
	case Dropbox:
		o["client_id"], o["client_secret"], o["token"] = c.ClientID, s.ClientSecret, s.Token
	case OneDrive:
		o["client_id"], o["client_secret"], o["token"] = c.ClientID, s.ClientSecret, s.Token
		o["drive_id"], o["drive_type"], o["region"] = c.DriveID, c.DriveType, "global"
		if c.DriveID == "" || c.DriveType == "" {
			return nil, "", fmt.Errorf("%w: drive", ErrConfig)
		}
	}
	if c.Kind == Gateway {
		return nil, "", fmt.Errorf("%w: gateway", ErrConfig)
	}
	if OAuth(c.Kind) && s.Token == "" {
		return nil, "", fmt.Errorf("%w: token", ErrConfig)
	}
	return o, root, nil
}

// Backend is a storage as a backend of objstore.
type Backend struct {
	f rfs.Fs
}

// Open connects a storage. save receives a renewed access token, to keep it.
func Open(ctx context.Context, c Config, s Secrets, save func(token string)) (*Backend, error) {
	o, root, err := options(c, s)
	if err != nil {
		return nil, err
	}
	info, err := rfs.Find(c.Kind)
	if err != nil {
		return nil, err
	}
	// Only the settings given and the defaults of the backend count: no configuration file and
	// no environment variables of rclone.
	m := configmap.New()
	m.AddGetter(o, configmap.PriorityNormal)
	m.AddGetter(defaults{info.Options}, configmap.PriorityDefault)
	m.AddSetter(&tokenSaver{values: o, save: save})
	f, err := info.NewFs(ctx, "lighthouse-storage", root, m)
	if err != nil && !errors.Is(err, rfs.ErrorIsFile) {
		return nil, err
	}
	return &Backend{f: f}, nil
}

func notFound(err error) error {
	if errors.Is(err, rfs.ErrorObjectNotFound) || errors.Is(err, rfs.ErrorDirNotFound) || errors.Is(err, rfs.ErrorIsDir) {
		return fs.ErrNotExist
	}
	return err
}

// Put stores a file; it is listed only when the upload completed.
func (b *Backend) Put(ctx context.Context, name string, r io.Reader) (int64, error) {
	if !objstore.CleanName(name) {
		return 0, objstore.ErrName
	}
	obj, err := operations.Rcat(ctx, b.f, name, io.NopCloser(r), time.Now(), nil)
	if err != nil {
		return 0, err
	}
	return obj.Size(), nil
}

// Open reads a file.
func (b *Backend) Open(ctx context.Context, name string) (io.ReadCloser, error) {
	if !objstore.CleanName(name) {
		return nil, objstore.ErrName
	}
	obj, err := b.f.NewObject(ctx, name)
	if err != nil {
		return nil, notFound(err)
	}
	return obj.Open(ctx)
}

// Size tells the size of a file.
func (b *Backend) Size(ctx context.Context, name string) (int64, error) {
	if !objstore.CleanName(name) {
		return 0, objstore.ErrName
	}
	obj, err := b.f.NewObject(ctx, name)
	if err != nil {
		return 0, notFound(err)
	}
	return obj.Size(), nil
}

// Remove deletes a file; a missing one is no error.
func (b *Backend) Remove(ctx context.Context, name string) error {
	if !objstore.CleanName(name) {
		return objstore.ErrName
	}
	obj, err := b.f.NewObject(ctx, name)
	if err != nil {
		if errors.Is(notFound(err), fs.ErrNotExist) {
			return nil
		}
		return err
	}
	return obj.Remove(ctx)
}

// List calls fn for every file below a folder.
func (b *Backend) List(ctx context.Context, dir string, fn func(name string, size int64) error) error {
	if !objstore.CleanName(dir) {
		return objstore.ErrName
	}
	err := walk.ListR(ctx, b.f, dir, true, -1, walk.ListObjects, func(entries rfs.DirEntries) error {
		for _, e := range entries {
			if obj, ok := e.(rfs.Object); ok {
				if err := fn(obj.Remote(), obj.Size()); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if errors.Is(notFound(err), fs.ErrNotExist) {
		return nil
	}
	return err
}

// Test writes, reads back and removes a small file below a folder.
func (b *Backend) Test(ctx context.Context, dir string) error {
	name := dir + "/.lighthouse-test-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	want := "lighthouse " + name
	if _, err := b.Put(ctx, name, strings.NewReader(want)); err != nil {
		return err
	}
	defer b.Remove(context.WithoutCancel(ctx), name)
	rc, err := b.Open(ctx, name)
	if err != nil {
		return err
	}
	got, err := io.ReadAll(io.LimitReader(rc, 1<<10))
	rc.Close()
	if err != nil {
		return err
	}
	if string(got) != want {
		return errors.New("storage: read back something else")
	}
	return nil
}

func init() {
	// rclone reports nothing itself: its errors come back to the caller.
	ci := rfs.GetConfig(context.Background())
	ci.LogLevel = rfs.LogLevelCritical
	// A storage that does not answer is tried again later as a whole; a few retries per request suffice.
	ci.LowLevelRetries = 3
}

// RemoveAll deletes a folder with everything in it; a missing one is no error.
func (b *Backend) RemoveAll(ctx context.Context, dir string) error {
	if !objstore.CleanName(dir) {
		return objstore.ErrName
	}
	if _, err := b.f.List(ctx, dir); errors.Is(notFound(err), fs.ErrNotExist) {
		return nil
	}
	err := operations.Purge(ctx, b.f, dir)
	if errors.Is(notFound(err), fs.ErrNotExist) {
		return nil
	}
	return err
}
