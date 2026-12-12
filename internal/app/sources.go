package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"syscall"
	"time"

	"lighthouse/internal/lang"
	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// A plugin of the repository can have an address it is fetched from. Lighthouse loads the
// package from there itself, checks it like an upload and keeps it in the repository; sites
// only ever get it from the repository. A later look asks the server first whether the file
// changed and loads it only then.

const (
	sourceDefaultLimitMB = 50
	sourceMaxLimitMB     = repo.MaxPackageSize >> 20
	sourceEvery          = 24 * time.Hour
	sourceTimeout        = 15 * time.Minute
)

var (
	errSourceAddress  = errors.New("address not allowed")
	errSourceTooLarge = errors.New("file too large")
)

// SourceInput is what can be set at the source of a plugin.
type SourceInput struct {
	URL     string `json:"url"`
	Auto    bool   `json:"auto"`
	LimitMB int    `json:"limit_mb"`
}

// SourceResult says what a look at a source did.
type SourceResult struct {
	// Changed: a new version came into the repository.
	Changed bool               `json:"changed"`
	Version string             `json:"version,omitempty"`
	Message string             `json:"message"`
	Source  store.PluginSource `json:"source"`
}

// what the server says about the file without sending it
type sourceFacts struct {
	etag, modified string
	size           int64
}

// known reports whether the facts can tell a changed file from an unchanged one.
func (f sourceFacts) known() bool { return f.etag != "" || f.modified != "" }

// normalizeSourceURL checks an address: https, a host, no credentials inside.
func (a *App) normalizeSourceURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || len(raw) > 2000 || u.User != nil {
		return "", Invalid("sources.address_invalid")
	}
	if u.Scheme != "https" && !(a.Cfg.AllowInsecure && u.Scheme == "http") {
		return "", Invalid("sources.https_only")
	}
	u.Fragment = ""
	return u.String(), nil
}

// sharedAddressSpace is the range of carrier-grade NAT (RFC 6598); it is not public either.
var sharedAddressSpace = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// sourceAddressAllowed reports whether a source may be loaded from this address.
func (a *App) sourceAddressAllowed(ip net.IP) bool {
	if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	return a.Cfg.SourcesAllowPrivate || !(ip.IsPrivate() || sharedAddressSpace.Contains(ip))
}

// sourceClient loads from addresses an administrator named. It never talks to the machine
// itself or to link-local addresses, to private networks only when LIGHTHOUSE_SOURCES_ALLOW_PRIVATE
// allows it, and follows a few redirects only to https.
func (a *App) sourceClient() *http.Client {
	dialer := &net.Dialer{Timeout: 15 * time.Second, Control: func(network, address string, _ syscall.RawConn) error {
		if a.Cfg.AllowInsecure {
			return nil
		}
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return errSourceAddress
		}
		if !a.sourceAddressAllowed(net.ParseIP(host)) {
			return errSourceAddress
		}
		return nil
	}}
	return &http.Client{
		Timeout: sourceTimeout,
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment, DialContext: dialer.DialContext, TLSHandshakeTimeout: 15 * time.Second,
			ResponseHeaderTimeout: time.Minute, MaxIdleConns: 2, IdleConnTimeout: 30 * time.Second, DisableCompression: true,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if req.URL.Scheme != "https" && !a.Cfg.AllowInsecure {
				return errSourceAddress
			}
			return nil
		},
	}
}

func factsOf(res *http.Response) sourceFacts {
	return sourceFacts{etag: res.Header.Get("ETag"), modified: res.Header.Get("Last-Modified"), size: res.ContentLength}
}

// sourceHead asks for the facts of the file; ok is false when the server does not answer that.
func (a *App) sourceHead(ctx context.Context, address string) (sourceFacts, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, address, nil)
	if err != nil {
		return sourceFacts{}, false
	}
	res, err := a.sourceClient().Do(req)
	if err != nil {
		return sourceFacts{}, false
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return sourceFacts{}, false
	}
	return factsOf(res), true
}

// sourceFetch loads the file, at most limit bytes of it.
func (a *App) sourceFetch(ctx context.Context, address string, limit int64) ([]byte, sourceFacts, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, sourceFacts{}, Invalid("sources.address_invalid")
	}
	res, err := a.sourceClient().Do(req)
	if err != nil {
		if errors.Is(err, errSourceAddress) {
			return nil, sourceFacts{}, Invalid("sources.address_refused")
		}
		return nil, sourceFacts{}, InvalidP("sources.not_reachable", lang.Params{"error": transportReason(err)})
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, sourceFacts{}, InvalidP("sources.status", lang.Params{"status": res.StatusCode})
	}
	if res.ContentLength > limit {
		return nil, factsOf(res), errSourceTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, sourceFacts{}, InvalidP("sources.not_reachable", lang.Params{"error": transportReason(err)})
	}
	if int64(len(data)) > limit {
		return nil, factsOf(res), errSourceTooLarge
	}
	return data, factsOf(res), nil
}

// unchanged reports whether the facts of now match the ones of the last load.
func unchanged(src store.PluginSource, now sourceFacts) bool {
	compared := 0
	if now.etag != "" && src.ETag != "" {
		if now.etag != src.ETag {
			return false
		}
		compared++
	}
	if now.modified != "" && src.Modified != "" {
		if now.modified != src.Modified {
			return false
		}
		compared++
	}
	if now.size > 0 && src.Size > 0 && now.size != src.Size {
		return false
	}
	return compared > 0
}

func sourceFileName(address, slug string) string {
	if u, err := url.Parse(address); err == nil {
		if base := path.Base(u.Path); strings.HasSuffix(strings.ToLower(base), ".zip") && len(base) < 120 {
			return base
		}
	}
	return slug + ".zip"
}

func sourceErrorText(err error) string {
	if e, ok := err.(*Error); ok {
		return e.Message
	}
	return err.Error()
}

// AddSource loads a package from an address into the repository and remembers the address at
// its plugin. The package is checked like an upload; a plugin of a coupled repository or one
// in the archive takes none.
func (a *App) AddSource(ctx context.Context, rawURL, actor string) (UploadResult, error) {
	address, err := a.normalizeSourceURL(rawURL)
	if err != nil {
		return UploadResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, sourceTimeout)
	defer cancel()
	data, facts, err := a.sourceFetch(ctx, address, repo.MaxPackageSize)
	if errors.Is(err, errSourceTooLarge) {
		return UploadResult{}, InvalidP("sources.too_large", lang.Params{"mb": repo.MaxPackageSize >> 20})
	}
	if err != nil {
		return UploadResult{}, err
	}
	info, err := repo.Inspect(data)
	if err != nil {
		return UploadResult{File: sourceFileName(address, "package"), Message: err.Error()}, nil
	}
	sum := sha256.Sum256(data)
	shaHex := hex.EncodeToString(sum[:])
	res := a.Upload(sourceFileName(address, info.Slug), data, actor, false)
	plugin, err := a.Store.PluginBySlug(info.Slug)
	if err != nil || plugin.RemoteID != 0 || plugin.ArchivedAt != 0 {
		return res, nil
	}
	if !res.OK {
		// The same package may be in the repository already; then only the address is new.
		known := false
		versions, _ := a.Store.Versions(plugin.ID)
		for _, v := range versions {
			known = known || v.SHA256 == shaHex
		}
		if !known {
			return res, nil
		}
		res.OK, res.PluginID, res.Message = true, plugin.ID, "@sources.attached"
	}
	at := a.Clock().Unix()
	src := store.PluginSource{PluginID: plugin.ID, URL: address, LimitMB: sourceDefaultLimitMB, ETag: facts.etag, Modified: facts.modified,
		Size: int64(len(data)), SHA256: shaHex, CheckedAt: at, FetchedAt: at, CreatedAt: at, CreatedBy: actor}
	if old, err := a.Store.PluginSource(plugin.ID); err == nil {
		src.Auto, src.LimitMB, src.CreatedAt, src.CreatedBy = old.Auto, old.LimitMB, old.CreatedAt, old.CreatedBy
	}
	if err := a.Store.SaveSource(src); err != nil {
		return res, err
	}
	a.Store.Audit(actor, "", "repo.source_set", plugin.Slug, lang.Ref("auditlog.source_set", lang.Params{"url": address}))
	return res, nil
}

// SetSource changes the address of a plugin or how it is looked at. A new address is loaded
// right away, so it is known to hold this plugin.
func (a *App) SetSource(ctx context.Context, plugin store.Plugin, in SourceInput, actor string) (SourceResult, error) {
	if plugin.RemoteID != 0 {
		return SourceResult{}, ErrForeignPackage
	}
	address, err := a.normalizeSourceURL(in.URL)
	if err != nil {
		return SourceResult{}, err
	}
	if in.LimitMB == 0 {
		in.LimitMB = sourceDefaultLimitMB
	}
	if in.LimitMB < 1 || in.LimitMB > sourceMaxLimitMB {
		return SourceResult{}, InvalidP("sources.limit_range", lang.Params{"max": sourceMaxLimitMB})
	}
	src, err := a.Store.PluginSource(plugin.ID)
	fresh := err != nil || src.URL != address
	if err != nil {
		src = store.PluginSource{PluginID: plugin.ID, CreatedAt: a.Clock().Unix(), CreatedBy: actor}
	}
	src.Auto, src.LimitMB = in.Auto, in.LimitMB
	if fresh {
		// What was known belongs to the old address.
		src.URL, src.ETag, src.Modified, src.Size, src.SHA256, src.CheckedAt, src.FetchedAt, src.State, src.Message = address, "", "", 0, "", 0, 0, "", ""
	}
	if err := a.Store.SaveSource(src); err != nil {
		return SourceResult{}, err
	}
	a.Store.Audit(actor, "", "repo.source_set", plugin.Slug, lang.Ref("auditlog.source_set", lang.Params{"url": address}))
	if fresh {
		return a.CheckSource(ctx, plugin, actor, false)
	}
	return SourceResult{Message: "@sources.saved", Source: src}, nil
}

// RemoveSource detaches a plugin from its address; its versions stay in the repository.
func (a *App) RemoveSource(plugin store.Plugin, actor string) error {
	if _, err := a.Store.PluginSource(plugin.ID); err != nil {
		return nil
	}
	if err := a.Store.DeleteSource(plugin.ID); err != nil {
		return err
	}
	a.Store.Audit(actor, "", "repo.source_removed", plugin.Slug, "@auditlog.source_removed")
	return nil
}

// CheckSource looks at the address of a plugin: whether the file changed, and if so, whether
// it holds a version the repository does not have yet. A new version is stored like an upload
// and goes nowhere by itself. regular marks the look that runs on its own: it loads a file
// whose server does not say whether it changed only up to the limit of the source.
func (a *App) CheckSource(ctx context.Context, plugin store.Plugin, actor string, regular bool) (SourceResult, error) {
	src, err := a.Store.PluginSource(plugin.ID)
	if err != nil {
		return SourceResult{}, Fail(http.StatusNotFound, "NOT_FOUND", "sources.none")
	}
	ctx, cancel := context.WithTimeout(ctx, sourceTimeout)
	defer cancel()
	at := a.Clock().Unix()
	done := func(state, message string, changed bool, version string) (SourceResult, error) {
		src.CheckedAt, src.State, src.Message = at, state, message
		if err := a.Store.SaveSource(src); err != nil {
			return SourceResult{}, err
		}
		return SourceResult{Changed: changed, Version: version, Message: message, Source: src}, nil
	}
	facts, answered := a.sourceHead(ctx, src.URL)
	if answered && src.SHA256 != "" && unchanged(src, facts) {
		return done("", "@sources.unchanged", false, "")
	}
	limit := int64(repo.MaxPackageSize)
	silent := !(answered && facts.known())
	if regular && silent {
		limit = int64(src.LimitMB) << 20
	}
	data, got, err := a.sourceFetch(ctx, src.URL, limit)
	if errors.Is(err, errSourceTooLarge) {
		if regular && silent {
			return done("check", "@sources.needs_check", false, "")
		}
		return done("failed", lang.Ref("sources.too_large", lang.Params{"mb": repo.MaxPackageSize >> 20}), false, "")
	}
	if err != nil {
		return done("failed", sourceErrorText(err), false, "")
	}
	sum := sha256.Sum256(data)
	shaHex := hex.EncodeToString(sum[:])
	src.ETag, src.Modified, src.Size, src.FetchedAt = got.etag, got.modified, int64(len(data)), at
	if shaHex == src.SHA256 {
		return done("", "@sources.unchanged", false, "")
	}
	res := a.UploadAs(sourceFileName(src.URL, plugin.Slug), data, actor, false, plugin.Slug)
	if !res.OK {
		// The file changed but brought nothing the repository can take: the same version with
		// other content, another plugin, a broken package.
		known := false
		versions, _ := a.Store.Versions(plugin.ID)
		for _, v := range versions {
			known = known || v.SHA256 == shaHex
		}
		if known {
			src.SHA256 = shaHex
			return done("", "@sources.unchanged", false, "")
		}
		return done("failed", res.Message, false, res.Version)
	}
	src.SHA256 = shaHex
	a.Store.Audit(actor, "", "repo.source_fetched", plugin.Slug, lang.Ref("auditlog.source_fetched", lang.Params{"version": res.Version}))
	return done("", lang.Ref("sources.fetched", lang.Params{"version": res.Version}), true, res.Version)
}

// checkSources looks at the sources that are set to be looked at regularly, once a day each.
func (a *App) checkSources() {
	list, err := a.Store.AutoSources()
	if err != nil {
		return
	}
	for _, src := range list {
		if a.Clock().Unix()-src.CheckedAt < int64(sourceEvery/time.Second) {
			continue
		}
		plugin, err := a.Store.Plugin(src.PluginID)
		if err != nil || plugin.RemoteID != 0 || plugin.ArchivedAt != 0 {
			continue
		}
		select {
		case <-a.stop:
			return
		default:
		}
		if res, err := a.CheckSource(context.Background(), plugin, systemActor, true); err != nil {
			a.Log.Warn("source not checked", "plugin", plugin.Slug, "err", err)
		} else if res.Source.State != "" {
			a.Log.Info("source needs a look", "plugin", plugin.Slug, "state", res.Source.State, "message", fmt.Sprint(res.Message))
		}
	}
}
