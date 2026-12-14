package app

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"lighthouse/internal/gateway"
	"lighthouse/internal/lang"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"lighthouse/internal/keys"
	"lighthouse/internal/protocol"
	"lighthouse/internal/store"
)

// CommandError is a failure reported by a site or by the transport to it.
type CommandError struct {
	Code    string
	Message string
}

func (e *CommandError) Error() string { return e.Message }

// SendCommand signs a command, sends it to the site and verifies the signed answer.
func (a *App) SendCommand(ctx context.Context, site store.Site, cmd string, args map[string]any, actor string, timeout time.Duration) (json.RawMessage, error) {
	return a.sendCommand(ctx, site, cmd, args, actor, timeout, keys.RandomToken(16))
}

// sendCommand is SendCommand with a given nonce, so a job item can be matched with a result
// that the site reports later.
func (a *App) sendCommand(ctx context.Context, site store.Site, cmd string, args map[string]any, actor string, timeout time.Duration, nonce string) (json.RawMessage, error) {
	if site.RemoteID != 0 {
		// Only the owning instance holds the key this site accepts.
		return nil, &CommandError{"REMOTE", "@command.remote_site"}
	}
	if a.Paused() {
		return nil, &CommandError{"PAUSED", "@command.paused"}
	}
	if site.Status != "paired" || site.SiteKey == "" || site.Endpoint == "" {
		return nil, &CommandError{"NOT_PAIRED", "@command.not_paired"}
	}
	if args == nil {
		args = map[string]any{}
	}
	if site.Mode == "pull" {
		if queuesForPoll(cmd) {
			return a.queueForPoll(site, cmd, args, actor)
		}
		return a.sendPull(ctx, site, cmd, args, actor, timeout)
	}
	now := time.Now()
	command := protocol.Command{
		V: protocol.Version, Instance: a.InstanceID(), Site: site.ID, Cmd: cmd, Args: args, Actor: actor,
		Iat: now.Unix(), Exp: now.Add(protocol.CommandLifetime).Unix(), Nonce: nonce,
	}
	body, err := json.Marshal(command)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, commandURL(site.Endpoint), bytes.NewReader(body))
	if err != nil {
		return nil, &CommandError{"TRANSPORT", "@command.bad_address"}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(protocol.SignatureHeader, a.Keys.Sign(body))
	req.Header.Set("User-Agent", "Lighthouse/"+a.Version)
	resp, err := a.siteHTTP.Do(req)
	if err != nil {
		// The cause goes to the service log as it is and into the message in short.
		a.Log.Warn("site not reached", "site", site.Name, "endpoint", site.Endpoint, "err", err)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, &CommandError{"TIMEOUT", "@command.timeout"}
		}
		var opErr *net.OpError
		if (errors.As(err, &opErr) && opErr.Op == "dial") || gatewayRefused(err) {
			return nil, &CommandError{"UNREACHABLE", transportReason(err)}
		}
		return nil, &CommandError{"TRANSPORT", transportReason(err)}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, &CommandError{"TRANSPORT", "@command.unreadable"}
	}
	sig := resp.Header.Get(protocol.SignatureHeader)
	if sig == "" {
		return nil, unsignedAnswer(resp)
	}
	if !keys.Verify(site.SiteKey, raw, sig) {
		return nil, &CommandError{"BAD_SIGNATURE", "@command.bad_signature"}
	}
	var answer protocol.Response
	if err := json.Unmarshal(raw, &answer); err != nil || answer.Site != site.ID || answer.Nonce != command.Nonce {
		return nil, &CommandError{"BAD_RESPONSE", "@command.wrong_answer"}
	}
	return answerResult(answer)
}

// unsignedAnswer names an answer that did not come from the connector. A site that is busy or
// whose server stands in the way answers with 502, 503 or 504; WordPress in maintenance mode
// (during an update) with 503 and Retry-After. Of the answer only the status and the kind of
// server are used, never its text.
func unsignedAnswer(resp *http.Response) *CommandError {
	status := resp.StatusCode
	if status != http.StatusBadGateway && status != http.StatusServiceUnavailable && status != http.StatusGatewayTimeout {
		return &CommandError{"NO_SIGNATURE", lang.Ref("command.no_signature", lang.Params{"status": status})}
	}
	if status == http.StatusServiceUnavailable && resp.Header.Get("Retry-After") != "" {
		return &CommandError{"UNAVAILABLE", "@command.maintenance"}
	}
	if server := serverKind(resp.Header.Get("Server")); server != "" {
		return &CommandError{"UNAVAILABLE", lang.Ref("command.unavailable_server", lang.Params{"status": status, "server": server})}
	}
	return &CommandError{"UNAVAILABLE", lang.Ref("command.unavailable", lang.Params{"status": status})}
}

// serverKind maps the server header of an answer to a known name; anything else is left out.
func serverKind(header string) string {
	h := strings.ToLower(header)
	for _, known := range []struct{ token, name string }{
		{"cloudflare", "Cloudflare"}, {"openresty", "OpenResty"}, {"nginx", "nginx"}, {"litespeed", "LiteSpeed"},
		{"apache", "Apache"}, {"caddy", "Caddy"}, {"traefik", "Traefik"}, {"varnish", "Varnish"}, {"microsoft-iis", "IIS"},
	} {
		if strings.Contains(h, known.token) {
			return known.name
		}
	}
	return ""
}

// Unavailable tells whether an error is a busy or blocked site that may answer again shortly.
func Unavailable(err error) bool {
	ce, ok := err.(*CommandError)
	return ok && ce.Code == "UNAVAILABLE"
}

// answerResult turns a verified answer of a site into its payload or an error.
func answerResult(answer protocol.Response) (json.RawMessage, error) {
	if answer.OK && answer.Code == "QUEUED" {
		// The site took the command into its queue; the result follows separately.
		return answer.Data, &CommandError{"QUEUED", "@command.queued_at_site"}
	}
	if !answer.OK {
		msg := answer.Error
		if msg == "" {
			msg = "@command.refused"
		}
		if answer.Code == "CLOCK" {
			msg = lang.Ref("command.clock", lang.Params{"time": lang.DateTimeSeconds(time.Unix(answer.Time, 0).UTC()) + " UTC"})
		}
		return answer.Data, &CommandError{answer.Code, msg}
	}
	return answer.Data, nil
}

func commandURL(endpoint string) string { return routeURL(endpoint, "command") }

// LoginURL returns the address the browser posts the one-time login token to.
func LoginURL(endpoint string) string { return routeURL(endpoint, "login") }

// routeURL appends a route to the REST namespace address reported by the connector.
func routeURL(endpoint, route string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return endpoint
	}
	// Sites without pretty permalinks expose the REST API as ?rest_route=/namespace/.
	if base := u.Query().Get("rest_route"); base != "" {
		q := u.Query()
		q.Set("rest_route", strings.TrimRight(base, "/")+"/"+route)
		u.RawQuery = q.Encode()
		return u.String()
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/" + route
	return u.String()
}

// transportReason names why a site could not be reached: the name, a refused or broken
// connection, the certificate or no route to the server.
// gatewayRefused reports whether the gateway turned the request away before sending it on, so
// that the command surely did not reach the site.
func gatewayRefused(err error) bool {
	var ge *gateway.Error
	if !errors.As(err, &ge) {
		return false
	}
	var op *net.OpError
	return ge.Reason == "token refused" || strings.HasPrefix(ge.Reason, "HTTP ") || strings.HasPrefix(ge.Reason, "target not allowed") || ge.Reason == "no allow list on the gateway" ||
		(ge.Reason == "not reachable" && errors.As(ge.Err, &op) && op.Op == "dial")
}

func transportReason(err error) string {
	var ge *gateway.Error
	if errors.As(err, &ge) {
		return lang.Ref("command.gateway_failed", lang.Params{"name": ge.Gateway, "problem": gatewayProblem(err)})
	}
	var dnsErr *net.DNSError
	var certErr *tls.CertificateVerificationError
	var unknown x509.UnknownAuthorityError
	var host x509.HostnameError
	var invalid x509.CertificateInvalidError
	var opErr *net.OpError
	switch {
	case errors.As(err, &dnsErr):
		return "@command.unreachable_dns"
	case errors.As(err, &certErr), errors.As(err, &unknown), errors.As(err, &host), errors.As(err, &invalid):
		return "@command.unreachable_cert"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "@command.unreachable_refused"
	case errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETUNREACH):
		return "@command.unreachable_route"
	case errors.As(err, &opErr) && opErr.Op == "dial" && opErr.Timeout():
		return "@command.unreachable_silent"
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF),
		strings.Contains(err.Error(), "server closed idle connection"):
		return "@command.unreachable_reset"
	}
	return "@command.unreachable"
}
