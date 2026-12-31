package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"lighthouse/internal/gateway"
	"lighthouse/internal/keys"
	"lighthouse/internal/lang"
	"lighthouse/internal/store"
)

// Routes of a site.
const (
	RouteDirect      = ""
	RouteGatewayPref = "gw:"   // always through the gateway
	RouteAutoPref    = "auto:" // directly, through the gateway when the site refuses the connection
)

// gatewayPreferFor is how long a site that refused a direct connection is reached through its
// gateway before the direct way is tried again.
const gatewayPreferFor = 10 * time.Minute

// gatewayCacheFor is how long the table of routes is used before it is read again.
const gatewayCacheFor = 15 * time.Second

// parseRoute splits a route into its kind ("gw", "auto" or "") and the gateway.
func parseRoute(route string) (kind, gatewayID string) {
	switch {
	case strings.HasPrefix(route, RouteGatewayPref):
		return "gw", strings.TrimPrefix(route, RouteGatewayPref)
	case strings.HasPrefix(route, RouteAutoPref):
		return "auto", strings.TrimPrefix(route, RouteAutoPref)
	}
	return "", ""
}

// RouteKind splits a route for the views: "gw", "auto" or "" and the gateway.
func RouteKind(route string) (string, string) { return parseRoute(route) }

// routeTable maps host names of sites to the way they are reached.
type routeTable struct {
	mu      sync.Mutex
	builtAt time.Time
	hosts   map[string]hostRoute
	prefer  map[string]time.Time // host -> until when the gateway is taken directly
}

type hostRoute struct {
	kind   string
	client *gateway.Client
}

// InvalidateRoutes makes the next request read the routes again.
func (a *App) InvalidateRoutes() {
	a.routes.mu.Lock()
	a.routes.builtAt = time.Time{}
	a.routes.mu.Unlock()
}

func (a *App) routeFor(host string) hostRoute {
	host = strings.ToLower(host)
	t := &a.routes
	t.mu.Lock()
	defer t.mu.Unlock()
	if time.Since(t.builtAt) > gatewayCacheFor || t.hosts == nil {
		t.hosts = a.buildRoutes()
		t.builtAt = time.Now()
	}
	return t.hosts[host]
}

func (a *App) buildRoutes() map[string]hostRoute {
	out := map[string]hostRoute{}
	sites, err := a.Store.Sites()
	if err != nil {
		return out
	}
	clients := map[string]*gateway.Client{}
	hosts := map[string][]string{} // gateway -> hosts of its sites
	for _, site := range sites {
		kind, id := parseRoute(site.Route)
		if kind == "" || site.RemoteID != 0 {
			continue
		}
		c, ok := clients[id]
		if !ok {
			c = a.gatewayClient(id)
			clients[id] = c
		}
		if c == nil {
			continue
		}
		for _, raw := range []string{site.URL, site.Endpoint} {
			if u, err := parseHTTPURL(raw); err == nil {
				host := strings.ToLower(u.Hostname())
				out[host] = hostRoute{kind, c}
				hosts[id] = append(hosts[id], host)
			}
		}
	}
	for id, c := range clients {
		if c != nil {
			c.Allow = gateway.NormalAllow(append(c.Allow, hosts[id]...))
		}
	}
	return out
}

// gatewayHosts lists the hosts of the sites that are reached through a gateway.
func (a *App) gatewayHosts(id string) []string {
	hosts := []string{}
	sites, err := a.Store.Sites()
	if err != nil {
		return hosts
	}
	for _, site := range sites {
		if kind, gw := parseRoute(site.Route); kind == "" || gw != id || site.RemoteID != 0 {
			continue
		}
		for _, raw := range []string{site.URL, site.Endpoint} {
			if u, err := parseHTTPURL(raw); err == nil {
				hosts = append(hosts, u.Hostname())
			}
		}
	}
	return gateway.NormalAllow(hosts)
}

// gatewayClient returns a client for the gateway, or nil when it is gone or unreadable. Its list
// holds the further targets only; whoever sends requests adds the hosts of the sites.
func (a *App) gatewayClient(id string) *gateway.Client {
	g, err := a.Store.Gateway(id)
	if err != nil {
		return nil
	}
	token, err := a.Keys.Decrypt(g.Secret)
	if err != nil {
		a.Log.Warn("gateway token unreadable", "gateway", g.Name, "err", err)
		return nil
	}
	return &gateway.Client{Name: g.Name, URL: g.URL, Token: token, HTTP: a.gatewayHTTP, Allow: gateway.NormalAllow(strings.Split(g.Extra, "\n"))}
}

func (a *App) preferGateway(host string) bool {
	a.routes.mu.Lock()
	defer a.routes.mu.Unlock()
	return time.Now().Before(a.routes.prefer[host])
}

func (a *App) notePreferGateway(host string) {
	a.routes.mu.Lock()
	defer a.routes.mu.Unlock()
	if a.routes.prefer == nil {
		a.routes.prefer = map[string]time.Time{}
	}
	a.routes.prefer[host] = time.Now().Add(gatewayPreferFor)
}

// routeTransport sends each request to a site the way the site is to be reached.
type routeTransport struct {
	app  *App
	base http.RoundTripper
	// quick is used for the direct try of an automatic route: it gives up on a silent site
	// soon enough that the gateway still has time.
	quick http.RoundTripper
}

func newRouteTransport(a *App, base http.RoundTripper) *routeTransport {
	quick := http.DefaultTransport.(*http.Transport).Clone()
	quick.DialContext = (&net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	if b, ok := base.(*http.Transport); ok && b.DisableKeepAlives {
		quick.DisableKeepAlives = true
	}
	return &routeTransport{app: a, base: base, quick: quick}
}

// refusedOnTheWay reports whether a request never reached the site: the connection was not
// made at all. Only then may it go out a second time, through the gateway.
func refusedOnTheWay(err error) bool {
	var op *net.OpError
	var dns *net.DNSError
	return (errors.As(err, &op) && op.Op == "dial") || errors.As(err, &dns)
}

func (t *routeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	host := strings.ToLower(req.URL.Hostname())
	route := t.app.routeFor(host)
	switch {
	case route.client == nil || route.kind == "":
		return t.base.RoundTrip(req)
	case route.kind == "gw":
		return route.client.RoundTrip(req)
	}
	if t.app.preferGateway(host) {
		return route.client.RoundTrip(req)
	}
	resp, err := t.quick.RoundTrip(req)
	if err == nil || !refusedOnTheWay(err) {
		return resp, err
	}
	again := req.Clone(req.Context())
	if req.Body != nil {
		if req.GetBody == nil {
			return nil, err
		}
		body, gerr := req.GetBody()
		if gerr != nil {
			return nil, err
		}
		again.Body = body
	}
	t.app.notePreferGateway(host)
	t.app.Log.Info("site refused the direct way, using the gateway", "host", host, "gateway", route.client.Name, "err", err)
	return route.client.RoundTrip(again)
}

/* ---------------------------------------------------------------- management */

// validGatewayURL accepts https everywhere and http only for addresses inside the own network.
func validGatewayURL(raw string) (string, error) {
	u, err := parseHTTPURL(raw)
	if err != nil {
		return "", Invalid("errors.gateway_url_invalid")
	}
	if u.Scheme == "http" {
		ip := net.ParseIP(u.Hostname())
		if u.Hostname() != "localhost" && (ip == nil || !(ip.IsLoopback() || ip.IsPrivate())) {
			return "", Invalid("errors.gateway_https")
		}
	}
	u.Path = strings.TrimRight(u.Path, "/")
	return u.String(), nil
}

// CreateGateway stores a gateway and returns the token to give to its container.
func (a *App) CreateGateway(name, rawURL, actor, ip string) (store.Gateway, string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 80 {
		return store.Gateway{}, "", Invalid("errors.name_missing")
	}
	u, err := validGatewayURL(rawURL)
	if err != nil {
		return store.Gateway{}, "", err
	}
	token := keys.RandomToken(32)
	enc, err := a.Keys.Encrypt(token)
	if err != nil {
		return store.Gateway{}, "", err
	}
	g := store.Gateway{ID: newUUID(), Name: name, URL: u, Secret: enc, CreatedBy: actor}
	if err := a.Store.CreateGateway(g); err != nil {
		return store.Gateway{}, "", err
	}
	a.Store.Audit(actor, ip, "gateway.create", name, lang.Ref("auditlog.gateway_create", lang.Params{"url": u}))
	g, _ = a.Store.Gateway(g.ID)
	return g, token, nil
}

// maxGatewayExtra bounds the further targets of a gateway.
const maxGatewayExtra = 200

// gatewayExtra checks the further targets of a gateway: host names, or endings like ".example.org".
func gatewayExtra(list []string) (string, error) {
	out := gateway.NormalAllow(list)
	if len(out) > maxGatewayExtra {
		return "", InvalidP("errors.gateway_allow_many", lang.Params{"max": maxGatewayExtra})
	}
	for _, e := range out {
		if !gateway.ValidAllow(e) {
			return "", InvalidP("errors.gateway_allow_entry", lang.Params{"entry": truncateText(e, 80)})
		}
	}
	return strings.Join(out, "\n"), nil
}

// UpdateGateway changes name, address and further targets of a gateway.
func (a *App) UpdateGateway(id, name, rawURL string, extra []string, actor, ip string) (store.Gateway, error) {
	g, err := a.Store.Gateway(id)
	if err != nil {
		return g, Fail(http.StatusNotFound, "NOT_FOUND", "errors.gateway_not_found")
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 80 {
		return g, Invalid("errors.name_missing")
	}
	u, err := validGatewayURL(rawURL)
	if err != nil {
		return g, err
	}
	targets, err := gatewayExtra(extra)
	if err != nil {
		return g, err
	}
	if err := a.Store.UpdateGateway(id, name, u, targets); err != nil {
		return g, err
	}
	a.InvalidateRoutes()
	a.Store.Audit(actor, ip, "gateway.update", name, lang.Ref("auditlog.gateway_update", lang.Params{"url": u}))
	if targets != g.Extra {
		a.Store.Audit(actor, ip, "gateway.allow", name, lang.Ref("auditlog.gateway_allow", lang.Params{"targets": strings.ReplaceAll(targets, "\n", ", ")}))
	}
	return a.Store.Gateway(id)
}

// RevealGatewayToken returns the token of a gateway and notes that it was shown.
func (a *App) RevealGatewayToken(id, actor, ip string) (string, error) {
	g, err := a.Store.Gateway(id)
	if err != nil {
		return "", Fail(http.StatusNotFound, "NOT_FOUND", "errors.gateway_not_found")
	}
	token, err := a.Keys.Decrypt(g.Secret)
	if err != nil {
		return "", err
	}
	a.Store.Audit(actor, ip, "gateway.token_show", g.Name, "@auditlog.gateway_token_show")
	return token, nil
}

// RotateGatewayToken gives a gateway a new token; the container needs it before it works again.
func (a *App) RotateGatewayToken(id, actor, ip string) (string, error) {
	g, err := a.Store.Gateway(id)
	if err != nil {
		return "", Fail(http.StatusNotFound, "NOT_FOUND", "errors.gateway_not_found")
	}
	token := keys.RandomToken(32)
	enc, err := a.Keys.Encrypt(token)
	if err != nil {
		return "", err
	}
	if err := a.Store.SetGatewaySecret(id, enc); err != nil {
		return "", err
	}
	a.InvalidateRoutes()
	a.Store.Audit(actor, ip, "gateway.token_rotate", g.Name, "@auditlog.gateway_token_rotate")
	return token, nil
}

// DeleteGateway removes a gateway; its sites are reached directly again.
func (a *App) DeleteGateway(id, actor, ip string) error {
	g, err := a.Store.Gateway(id)
	if err != nil {
		return Fail(http.StatusNotFound, "NOT_FOUND", "errors.gateway_not_found")
	}
	if a.gatewayStorages(id) > 0 {
		return Fail(http.StatusConflict, "IN_USE", "errors.gateway_has_storages")
	}
	if err := a.Store.DeleteGateway(id); err != nil {
		return err
	}
	a.InvalidateRoutes()
	a.Store.Audit(actor, ip, "gateway.delete", g.Name, lang.Ref("auditlog.gateway_delete", lang.Params{"count": g.Sites}))
	return nil
}

// CheckGateway tests address and token of a gateway and notes the result.
func (a *App) CheckGateway(ctx context.Context, id string) (store.Gateway, error) {
	c := a.gatewayClient(id)
	if c == nil {
		return store.Gateway{}, Fail(http.StatusNotFound, "NOT_FOUND", "errors.gateway_not_found")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	c.Allow = gateway.NormalAllow(append(c.Allow, a.gatewayHosts(id)...))
	out, err := c.CheckAllow(ctx)
	if err == nil && out.Managed && out.AllowRev != gateway.AllowRev(c.Allow) {
		err = c.SendAllow(ctx) // the gateway was restarted, or the list changed since
	}
	problem, allow := "", ""
	if err != nil {
		problem = gatewayProblem(err)
	} else {
		allow = gatewayAllowValue(out)
	}
	a.Store.SetGatewayCheck(id, problem, out.Version, allow)
	g, err := a.Store.Gateway(id)
	if err == nil {
		a.noteGatewayAllow(a.ViewGateway(g))
	}
	return g, err
}

// gatewayAllowValue is what a check says about the list of allowed targets, as it is stored.
func gatewayAllowValue(out gateway.Response) string {
	switch {
	case out.NoAllow && !out.Managed:
		return "[]"
	case len(out.Allow) > 0 || out.Managed:
		list := []string{}
		for _, a := range out.Allow {
			if a = reportText(a, 200); a != "" && len(list) < 200 {
				list = append(list, a)
			}
		}
		if out.Managed {
			raw, _ := json.Marshal(managedAllow{Limit: list})
			return string(raw)
		}
		raw, _ := json.Marshal(list)
		return string(raw)
	}
	// Versions before 1.10 say nothing about it and relay to every host.
	return "old"
}

// managedAllow is what is stored about a gateway that takes the list of Lighthouse: the limit its
// container sets, if any.
type managedAllow struct {
	Limit []string `json:"limit"`
}

// GatewayView is a gateway with what its list of allowed targets means for its sites.
type GatewayView struct {
	store.Gateway
	// AllowState: "" not known yet, "managed" the gateway goes by the list of Lighthouse,
	// "limited" the same within the limit of its container. Versions before 1.14 know only the
	// list of the container: "list", "none" (relays nothing) or "old" (relays to every host).
	AllowState string `json:"allow_state"`
	// Allow is the list or limit of the container; Hosts are those of the sites, Extra the
	// further targets, which together make the list of Lighthouse.
	Allow []string `json:"allow"`
	Hosts []string `json:"hosts"`
	Extra []string `json:"extra"`
	// Missing are the hosts of its sites the list leaves out; Suggest a value for
	// LIGHTHOUSE_GATEWAY_ALLOW that covers all of them.
	Missing []string `json:"missing"`
	Suggest string   `json:"suggest"`
}

// ViewGateway describes the list of allowed targets of a gateway against the sites it serves.
func (a *App) ViewGateway(g store.Gateway) GatewayView {
	v := GatewayView{Gateway: g, Allow: []string{}, Missing: []string{}, Hosts: a.gatewayHosts(g.ID), Extra: gateway.NormalAllow(strings.Split(g.Extra, "\n"))}
	var managed managedAllow
	switch {
	case g.Allow == "":
	case g.Allow == "old":
		v.AllowState = "old"
	case strings.HasPrefix(g.Allow, "{") && json.Unmarshal([]byte(g.Allow), &managed) == nil:
		v.AllowState = "managed"
		if len(managed.Limit) > 0 {
			v.AllowState, v.Allow = "limited", managed.Limit
		}
	default:
		json.Unmarshal([]byte(g.Allow), &v.Allow)
		if v.Allow == nil {
			v.Allow = []string{}
		}
		v.AllowState = "list"
		if len(v.Allow) == 0 {
			v.AllowState = "none"
		}
	}
	hosts := gateway.NormalAllow(append(slices.Clone(v.Hosts), v.Extra...))
	if v.AllowState == "list" || v.AllowState == "none" || v.AllowState == "limited" {
		for _, h := range hosts {
			if !gateway.Allows(v.Allow, h) {
				v.Missing = append(v.Missing, h)
			}
		}
	}
	v.Suggest = strings.Join(append(slices.Clone(v.Allow), v.Missing...), ",")
	if v.AllowState == "old" || v.AllowState == "" {
		v.Suggest = strings.Join(hosts, ",")
	}
	return v
}

// ViewGateways lists the gateways with what their lists mean for their sites.
func (a *App) ViewGateways() ([]GatewayView, error) {
	list, err := a.Store.Gateways()
	if err != nil {
		return nil, err
	}
	out := make([]GatewayView, 0, len(list))
	for _, g := range list {
		out = append(out, a.ViewGateway(g))
	}
	return out, nil
}

// gatewayAllowProblem names what is wrong with the list of a gateway, empty when nothing is.
// A gateway without sites needs no list: it may only keep files.
func gatewayAllowProblem(v GatewayView) string {
	switch {
	case v.AllowState == "old":
		return "old"
	case len(v.Missing) > 0:
		return v.AllowState + ":" + strings.Join(v.Missing, ",")
	}
	return ""
}

// noteGatewayAllow tells the users once when the list of a gateway keeps sites from being reached
// or the gateway is a version that relays to every host.
func (a *App) noteGatewayAllow(v GatewayView) {
	problem := gatewayAllowProblem(v)
	if problem == v.AllowNote {
		return
	}
	a.Store.SetGatewayAllowNote(v.ID, problem)
	if problem == "" {
		return
	}
	l := lang.Default()
	value := v.Suggest
	if value == "" {
		value = "site.example.org"
	}
	p := lang.Params{"name": v.Name, "hosts": strings.Join(v.Missing, ", "), "value": value}
	subject, body := l.T("gateways.note_missing_subject", p), l.T("gateways.note_missing_body", p)
	switch {
	case v.AllowState == "old":
		subject, body = l.T("gateways.note_old_subject", p), l.T("gateways.note_old_body", p)
	case v.AllowState == "limited":
		body = l.T("gateways.note_limited_body", p)
	case v.AllowState == "none":
		subject, body = l.T("gateways.note_none_subject", p), l.T("gateways.note_none_body", p)
	}
	a.announce(Note{Event: EventReach, Level: LevelWarn, Subject: subject, Body: body, At: a.Clock().Unix(), Ref: fmt.Sprintf("gwallow:%s:%d", v.ID, a.Clock().UnixNano())})
}

// gatewayCheckInterval is how often every gateway is checked in the background.
const gatewayCheckInterval = time.Hour

// gatewayCheckTick checks the gateways whose last check is older than the interval.
func (a *App) gatewayCheckTick() {
	list, err := a.Store.Gateways()
	if err != nil {
		return
	}
	for _, g := range list {
		if g.CheckedAt > a.Clock().Add(-gatewayCheckInterval).Unix() {
			continue
		}
		a.CheckGateway(context.Background(), g.ID)
	}
}

// gatewayProblem says in words what went wrong with the gateway itself.
func gatewayProblem(err error) string {
	var ge *gateway.Error
	if !errors.As(err, &ge) {
		return lang.Ref("monitor.gateway_other", lang.Params{"error": truncateText(err.Error(), 160)})
	}
	switch {
	case ge.Reason == "token refused":
		return "@monitor.gateway_token"
	case ge.Reason == "answer not signed":
		return "@monitor.gateway_signature"
	case ge.Reason == "not reachable":
		return lang.Ref("monitor.gateway_unreachable", lang.Params{"error": truncateText(probeError(ge.Err), 160)})
	case strings.HasPrefix(ge.Reason, "target not allowed"):
		return "@monitor.gateway_not_allowed"
	case ge.Reason == "no allow list on the gateway":
		return "@monitor.gateway_no_allow"
	case strings.HasPrefix(ge.Reason, "internal address"):
		return "@monitor.gateway_internal"
	}
	return lang.Ref("monitor.gateway_other", lang.Params{"error": truncateText(ge.Reason, 160)})
}

// SetSiteRoute sets how Lighthouse reaches a site.
func (a *App) SetSiteRoute(site store.Site, route, actor, ip string) error {
	if site.RemoteID != 0 {
		return Invalid("errors.remote_site")
	}
	kind, id := parseRoute(route)
	if route != RouteDirect && kind == "" {
		return Invalid("errors.route_invalid")
	}
	name := ""
	if kind != "" {
		g, err := a.Store.Gateway(id)
		if err != nil {
			return Invalid("errors.gateway_not_found")
		}
		name = g.Name
	}
	if err := a.Store.SetSiteRoute(site.ID, route); err != nil {
		return err
	}
	// A site that now goes through a gateway may be missing from its list of allowed targets.
	if kind != "" {
		if g, err := a.Store.Gateway(id); err == nil {
			a.noteGatewayAllow(a.ViewGateway(g))
		}
	}
	a.InvalidateRoutes()
	a.routes.mu.Lock()
	for _, raw := range []string{site.URL, site.Endpoint} {
		if u, err := parseHTTPURL(raw); err == nil {
			delete(a.routes.prefer, strings.ToLower(u.Hostname()))
		}
	}
	a.routes.mu.Unlock()
	text := "@auditlog.route_direct"
	switch kind {
	case "gw":
		text = lang.Ref("auditlog.route_gateway", lang.Params{"name": name})
	case "auto":
		text = lang.Ref("auditlog.route_auto", lang.Params{"name": name})
	}
	a.Store.Audit(actor, ip, "site.route", site.Name, text)
	return nil
}
