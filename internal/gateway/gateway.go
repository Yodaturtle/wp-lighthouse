// Package gateway relays the requests of Lighthouse to sites through a second place in the
// network. A site that refuses the address of the Lighthouse server, or that can only be
// reached from inside another network, is reached through the gateway instead.
//
// Lighthouse sends each request as a signed envelope over plain HTTPS, so the gateway can sit
// behind any reverse proxy. Commands to the connector stay signed end to end: a gateway can
// delay or drop them, but it can neither forge nor change them.
package gateway

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Headers of the envelope.
const (
	HeaderTime      = "X-Gateway-Time"
	HeaderNonce     = "X-Gateway-Nonce"
	HeaderSignature = "X-Gateway-Signature"
)

// Limits of one relayed request.
const (
	MaxEnvelope    = 48 << 20 // request envelope, Base64 included
	MaxBody        = 32 << 20 // body of the answer of a site
	MaxTimeout     = 15 * time.Minute
	DefaultTimeout = 60 * time.Second
	ClockSkew      = 2 * time.Minute
)

// Error kinds the gateway reports when the site could not be reached.
const (
	KindRefused          = "refused"
	KindReset            = "reset"
	KindTimeout          = "timeout"
	KindDNS              = "dns"
	KindCert             = "cert"
	KindRoute            = "route"
	KindRefusedByGateway = "denied"      // the target is not allowed on this gateway
	KindNoAllowList      = "no_allow"    // the gateway has no list of allowed targets and relays nothing
	KindStaleAllow       = "stale_allow" // the list of Lighthouse held here is not its current one
	KindInternal         = "internal"    // the address belongs to an internal network
	KindOther            = "other"
)

// Request is what Lighthouse asks the gateway to send.
type Request struct {
	Method  string              `json:"method"`
	URL     string              `json:"url"`
	Header  map[string][]string `json:"header,omitempty"`
	Body    []byte              `json:"body,omitempty"`
	Timeout int                 `json:"timeout,omitempty"` // seconds
	// AllowRev names the list of allowed targets Lighthouse goes by (from version 1.14).
	AllowRev string `json:"allow_rev,omitempty"`
}

// Response is what the gateway got back from the site, or why it got nothing.
type Response struct {
	Status       int                 `json:"status,omitempty"`
	Header       map[string][]string `json:"header,omitempty"`
	Body         []byte              `json:"body,omitempty"`
	CertNotAfter int64               `json:"cert_not_after,omitempty"`
	Error        string              `json:"error,omitempty"`
	Detail       string              `json:"detail,omitempty"`
	Version      string              `json:"version,omitempty"`
	// Allow is the limit of the container, sent with the answer to a check; NoAllow says that
	// there is neither a limit nor a list of Lighthouse, so that the gateway relays nothing.
	Allow   []string `json:"allow,omitempty"`
	NoAllow bool     `json:"no_allow,omitempty"`
	// Managed: the gateway takes the list of Lighthouse; AllowRev names the one it holds.
	Managed  bool   `json:"managed,omitempty"`
	AllowRev string `json:"allow_rev,omitempty"`
}

func bodyHash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// SignRequest signs an envelope with the token shared by Lighthouse and the gateway.
func SignRequest(token, ts, nonce string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(token))
	fmt.Fprintf(mac, "lighthouse-gateway-v1\n%s\n%s\n%s", ts, nonce, bodyHash(body))
	return hex.EncodeToString(mac.Sum(nil))
}

// SignAnswer signs the answer to the request with this nonce.
func SignAnswer(token, nonce string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(token))
	fmt.Fprintf(mac, "lighthouse-gateway-v1-answer\n%s\n%s", nonce, bodyHash(body))
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyAnswer checks the signature of an answer.
func VerifyAnswer(token, nonce string, body []byte, signature string) bool {
	return hmac.Equal([]byte(SignAnswer(token, nonce, body)), []byte(signature))
}

// Handler serves the gateway: /relay for signed envelopes, /check to test the token, /allow for
// the list of allowed targets, /healthz.
type Handler struct {
	Token   string
	Allow   []string // limit of the container: host names or suffixes (".example.org"); empty: none
	Version string
	Log     *slog.Logger
	Client  *http.Client
	// Store is the folder in which the gateway keeps files for Lighthouse; nil: it keeps none.
	Store *os.Root
	now   func() time.Time

	mu     sync.Mutex
	nonces map[string]time.Time
	// managed is the list Lighthouse handed over; managedRev names it, empty until it came.
	managed    []string
	managedRev string
}

// NewHandler returns a gateway with the shared token.
// errLocalTarget refuses addresses of the gateway's own machine and link-local addresses.
var errLocalTarget = errors.New("address of the gateway's own machine or link-local")

// errInternalTarget refuses addresses of internal networks the container does not name itself.
var errInternalTarget = errors.New("address of an internal network")

func NewHandler(token string, allow []string, version string, log *slog.Logger) *Handler {
	return NewHandlerLocal(token, allow, version, log, false)
}

// NewHandlerLocal is NewHandler; local also lets the gateway reach its own machine, for tests only.
func NewHandlerLocal(token string, allow []string, version string, log *slog.Logger, local bool) *Handler {
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return errLocalTarget
		}
		ip := net.ParseIP(host)
		if ip == nil {
			return errLocalTarget
		}
		if local {
			return nil
		}
		if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
			return errLocalTarget
		}
		// Internal networks are reached only where the container itself names the hosts.
		if len(allow) == 0 && internalAddress(ip) {
			return errInternalTarget
		}
		return nil
	}}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = dialer.DialContext
	tr.Proxy = nil // the gateway itself is the other place in the network
	tr.TLSHandshakeTimeout = 15 * time.Second
	return &Handler{
		Token: token, Allow: allow, Version: version, Log: log, now: time.Now, nonces: map[string]time.Time{},
		Client: &http.Client{
			Transport: tr,
			// Redirects go back to Lighthouse, which decides about them as for a direct request.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	head := w.Header()
	head.Set("Cache-Control", "no-store")
	head.Set("X-Content-Type-Options", "nosniff")
	head.Set("Referrer-Policy", "no-referrer")
	head.Set("X-Robots-Tag", "noindex, nofollow")
	switch r.URL.Path {
	case "/healthz":
		head.Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("ok"))
	case "/robots.txt":
		head.Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("User-agent: *\nDisallow: /\n"))
	case "/relay", "/check", "/store", "/allow":
		h.relay(w, r)
	default:
		// Anything else gets an empty answer: nothing tells a visitor what runs here.
		w.WriteHeader(http.StatusNotFound)
	}
}

// fresh notes a nonce and reports whether it is new; old nonces are forgotten after the time
// window in which their envelope could still be accepted.
func (h *Handler) fresh(nonce string, now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for n, at := range h.nonces {
		if now.Sub(at) > 2*ClockSkew {
			delete(h.nonces, n)
		}
	}
	if _, seen := h.nonces[nonce]; seen || len(h.nonces) > 100000 {
		return false
	}
	h.nonces[nonce] = now
	return true
}

func (h *Handler) relay(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, MaxEnvelope+1))
	if err != nil || len(raw) > MaxEnvelope {
		http.Error(w, "envelope too large", http.StatusRequestEntityTooLarge)
		return
	}
	ts, nonce, sig := r.Header.Get(HeaderTime), r.Header.Get(HeaderNonce), r.Header.Get(HeaderSignature)
	sec, err := strconv.ParseInt(ts, 10, 64)
	now := h.now()
	if err != nil || len(nonce) < 16 || len(nonce) > 128 || !hmac.Equal([]byte(SignRequest(h.Token, ts, nonce, raw)), []byte(sig)) {
		h.Log.Warn("gateway request refused", "reason", "signature", "from", r.RemoteAddr)
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if d := now.Sub(time.Unix(sec, 0)); d > ClockSkew || d < -ClockSkew {
		h.Log.Warn("gateway request refused", "reason", "time", "from", r.RemoteAddr)
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if !h.fresh(nonce, now) {
		h.Log.Warn("gateway request refused", "reason", "replay", "from", r.RemoteAddr)
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if r.URL.Path == "/store" {
		answer := h.serveStore(raw)
		answer.Version = h.Version
		if answer.Error != "" && answer.Error != StoreMissing {
			h.Log.Warn("gateway store refused", "error", answer.Error, "detail", answer.Detail)
		}
		h.answer(w, nonce, answer)
		return
	}
	var out Response
	out.Version = h.Version
	if r.URL.Path == "/check" {
		h.mu.Lock()
		out.AllowRev = h.managedRev
		h.mu.Unlock()
		out.Managed, out.Allow, out.NoAllow = true, h.Allow, len(h.Allow) == 0 && out.AllowRev == ""
	}
	if r.URL.Path == "/allow" {
		var in allowList
		if json.Unmarshal(raw, &in) != nil {
			http.Error(w, "bad envelope", http.StatusBadRequest)
			return
		}
		out = h.takeAllow(in)
		out.Version = h.Version
	}
	if r.URL.Path == "/relay" {
		var req Request
		if json.Unmarshal(raw, &req) != nil {
			http.Error(w, "bad envelope", http.StatusBadRequest)
			return
		}
		out = h.forward(r.Context(), req)
		out.Version = h.Version
	}
	h.answer(w, nonce, out)
}

// answer sends a signed answer.
func (h *Handler) answer(w http.ResponseWriter, nonce string, out any) {
	body, _ := json.Marshal(out)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set(HeaderSignature, SignAnswer(h.Token, nonce, body))
	w.Write(body)
}

// allowed reports whether the gateway may send to this host.
func (h *Handler) allowed(host string) bool {
	return Allows(h.Allow, host)
}

// Allows reports whether a list of allowed targets (host names, or endings like ".example.org")
// covers a host. An empty list covers none.
func Allows(list []string, host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, a := range list {
		a = strings.ToLower(strings.TrimSpace(a))
		if a == "" {
			continue
		}
		if host == strings.TrimPrefix(a, ".") || (strings.HasPrefix(a, ".") && strings.HasSuffix(host, a)) {
			return true
		}
	}
	return false
}

// hopHeaders are not passed on: they belong to one connection, not to the request.
var hopHeaders = map[string]bool{"Connection": true, "Keep-Alive": true, "Proxy-Authenticate": true, "Proxy-Authorization": true, "Te": true, "Trailer": true, "Transfer-Encoding": true, "Upgrade": true, "Host": true, "Content-Length": true}

func (h *Handler) forward(parent context.Context, in Request) Response {
	u, err := url.Parse(in.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return Response{Error: KindOther, Detail: "invalid address"}
	}
	switch refused := h.refusal(u.Hostname(), in.AllowRev); refused {
	case KindStaleAllow:
		return Response{Error: refused} // Lighthouse hands its list over and asks again
	case KindNoAllowList:
		h.Log.Warn("gateway relays nothing: no list from Lighthouse and LIGHTHOUSE_GATEWAY_ALLOW is empty", "host", u.Hostname())
		return Response{Error: refused, Detail: u.Hostname()}
	case KindRefusedByGateway:
		h.Log.Warn("gateway target not allowed", "host", u.Hostname())
		return Response{Error: refused, Detail: u.Hostname()}
	}
	method := strings.ToUpper(in.Method)
	if method == "" {
		method = http.MethodGet
	}
	timeout := time.Duration(in.Timeout) * time.Second
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	timeout = min(timeout, MaxTimeout)
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(in.Body))
	if err != nil {
		return Response{Error: KindOther, Detail: "invalid request"}
	}
	for k, vs := range in.Header {
		if hopHeaders[http.CanonicalHeaderKey(k)] {
			continue
		}
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	started := time.Now()
	resp, err := h.Client.Do(req)
	if err != nil && errors.Is(err, errInternalTarget) {
		h.Log.Warn("gateway target is an internal address", "host", u.Hostname())
		return Response{Error: KindInternal, Detail: u.Hostname()}
	}
	if err != nil && errors.Is(err, errLocalTarget) {
		h.Log.Warn("gateway target not allowed", "host", u.Hostname())
		return Response{Error: KindRefusedByGateway, Detail: u.Hostname()}
	}
	if err != nil {
		kind := Classify(err)
		h.Log.Info("gateway relay failed", "host", u.Hostname(), "kind", kind, "err", err)
		return Response{Error: kind, Detail: trim(err.Error(), 300)}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		return Response{Error: Classify(err), Detail: trim(err.Error(), 300)}
	}
	if len(body) > MaxBody {
		return Response{Error: KindOther, Detail: "answer too large"}
	}
	out := Response{Status: resp.StatusCode, Header: map[string][]string{}, Body: body}
	for k, vs := range resp.Header {
		if !hopHeaders[k] {
			out.Header[k] = vs
		}
	}
	if resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0 {
		out.CertNotAfter = resp.TLS.PeerCertificates[0].NotAfter.Unix()
	}
	h.Log.Info("gateway relay", "host", u.Hostname(), "method", method, "status", resp.StatusCode, "ms", time.Since(started).Milliseconds())
	return out
}

func trim(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// Classify names why a site was not reached.
func Classify(err error) string {
	var dnsErr *net.DNSError
	var certErr *tls.CertificateVerificationError
	var unknownAuthority x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	var invalid x509.CertificateInvalidError
	var netErr net.Error
	switch {
	case errors.As(err, &dnsErr):
		return KindDNS
	case errors.As(err, &certErr), errors.As(err, &unknownAuthority), errors.As(err, &hostErr), errors.As(err, &invalid):
		return KindCert
	case errors.Is(err, syscall.ECONNREFUSED):
		return KindRefused
	case errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETUNREACH):
		return KindRoute
	case errors.As(err, &netErr) && netErr.Timeout(), errors.Is(err, context.DeadlineExceeded):
		return KindTimeout
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return KindReset
	}
	return KindOther
}

// Serve runs a gateway until the context ends.
func Serve(ctx context.Context, listen string, h *Handler) error {
	srv := &http.Server{Addr: listen, Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second}
	go func() {
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(shut)
	}()
	h.Log.Info("gateway listening", "listen", listen, "allow", strings.Join(h.Allow, ","))
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
