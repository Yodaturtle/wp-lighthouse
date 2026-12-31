package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Client sends requests through one gateway.
type Client struct {
	Name  string
	URL   string // base address of the gateway, e.g. https://gateway.example.org
	Token string
	HTTP  *http.Client
	// Allow is the list of allowed targets this gateway is to go by, in its normal form. The
	// gateway gets it when it holds another one, as after a restart. nil leaves the list to the gateway.
	Allow []string
}

// Error means the gateway itself failed: unreachable, refusing the token, or answering with a
// wrong signature. It is not a statement about the site behind it.
type Error struct {
	Gateway string
	Reason  string
	Err     error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("gateway %s: %s: %v", e.Gateway, e.Reason, e.Err)
	}
	return fmt.Sprintf("gateway %s: %s", e.Gateway, e.Reason)
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func newNonce() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// call posts a signed envelope and returns the verified answer.
func (c *Client) call(ctx context.Context, path string, envelope []byte) (Response, error) {
	var out Response
	raw, _, err := c.callRaw(ctx, path, envelope)
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, &Error{c.Name, "answer unreadable", err}
	}
	return out, nil
}

// callRaw posts a signed envelope and returns the answer once its signature is checked, with
// the HTTP status of the gateway.
func (c *Client) callRaw(ctx context.Context, path string, envelope []byte) ([]byte, int, error) {
	nonce, ts := newNonce(), strconv.FormatInt(time.Now().Unix(), 10)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.URL, "/")+path, bytes.NewReader(envelope))
	if err != nil {
		return nil, 0, &Error{c.Name, "invalid address", err}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(HeaderTime, ts)
	req.Header.Set(HeaderNonce, nonce)
	req.Header.Set(HeaderSignature, SignRequest(c.Token, ts, nonce, envelope))
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, 0, &Error{c.Name, "not reachable", err}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxEnvelope))
	if err != nil {
		return nil, resp.StatusCode, &Error{c.Name, "answer broken off", err}
	}
	if resp.StatusCode == http.StatusForbidden {
		return nil, resp.StatusCode, &Error{c.Name, "token refused", nil}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, &Error{c.Name, "HTTP " + strconv.Itoa(resp.StatusCode), nil}
	}
	if !VerifyAnswer(c.Token, nonce, raw, resp.Header.Get(HeaderSignature)) {
		return nil, resp.StatusCode, &Error{c.Name, "answer not signed", nil}
	}
	return raw, resp.StatusCode, nil
}

// Check tests address and token; it returns the version of the gateway.
func (c *Client) Check(ctx context.Context) (string, error) {
	out, err := c.CheckAllow(ctx)
	return out.Version, err
}

// CheckAllow tests address and token; the answer carries the version and, from version 1.10 of
// the gateway, its list of allowed targets.
func (c *Client) CheckAllow(ctx context.Context) (Response, error) {
	return c.call(ctx, "/check", []byte("{}"))
}

// SendAllow hands the list of allowed targets over to the gateway.
func (c *Client) SendAllow(ctx context.Context) error {
	raw, err := json.Marshal(allowList{Allow: c.Allow})
	if err != nil {
		return err
	}
	out, err := c.call(ctx, "/allow", raw)
	if err == nil && out.Error != "" {
		err = &Error{c.Name, "list refused: " + out.Detail, nil}
	}
	return err
}

// timeoutError is a timeout as the network packages report one.
type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

// siteError turns what the gateway reports into the error a direct request would have given,
// so that the messages about a site read the same on both ways.
func siteError(r Response, host string) error {
	dial := func(err error) error {
		return &net.OpError{Op: "dial", Net: "tcp", Err: err}
	}
	switch r.Error {
	case KindRefused:
		return dial(os.NewSyscallError("connect", syscall.ECONNREFUSED))
	case KindRoute:
		return dial(os.NewSyscallError("connect", syscall.EHOSTUNREACH))
	case KindTimeout:
		return dial(timeoutError{})
	case KindDNS:
		return dial(&net.DNSError{Err: "no such host", Name: host, IsNotFound: true})
	case KindCert:
		return &tls.CertificateVerificationError{Err: errors.New(r.Detail)}
	case KindReset:
		return &net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", syscall.ECONNRESET)}
	case KindRefusedByGateway:
		return &Error{Reason: "target not allowed on the gateway: " + r.Detail}
	case KindNoAllowList:
		return &Error{Reason: "no allow list on the gateway"}
	case KindInternal:
		return &Error{Reason: "internal address: " + r.Detail}
	}
	return errors.New(strings.TrimSpace("gateway: " + r.Detail))
}

// RoundTrip sends one request through the gateway.
func (c *Client) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		b, err := io.ReadAll(req.Body)
		req.Body.Close()
		if err != nil {
			return nil, err
		}
		body = b
	}
	timeout := DefaultTimeout
	if deadline, ok := req.Context().Deadline(); ok {
		timeout = time.Until(deadline)
	}
	env := Request{Method: req.Method, URL: req.URL.String(), Header: req.Header.Clone(), Body: body, Timeout: max(1, int(timeout.Seconds()))}
	if c.Allow != nil {
		env.AllowRev = AllowRev(c.Allow)
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return nil, err
	}
	out, err := c.call(req.Context(), "/relay", raw)
	if err == nil && out.Error == KindStaleAllow {
		// Nothing was sent to the site yet: the gateway gets the current list, then the request.
		if err = c.SendAllow(req.Context()); err == nil {
			out, err = c.call(req.Context(), "/relay", raw)
		}
	}
	if err != nil {
		var ge *Error
		if errors.As(err, &ge) && ge.Gateway == "" {
			ge.Gateway = c.Name
		}
		return nil, err
	}
	if out.Error != "" {
		err := siteError(out, req.URL.Hostname())
		var ge *Error
		if errors.As(err, &ge) {
			ge.Gateway = c.Name
		}
		return nil, err
	}
	resp := &http.Response{
		Status: strconv.Itoa(out.Status) + " " + http.StatusText(out.Status), StatusCode: out.Status,
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header(out.Header), Body: io.NopCloser(bytes.NewReader(out.Body)), ContentLength: int64(len(out.Body)), Request: req,
	}
	if resp.Header == nil {
		resp.Header = http.Header{}
	}
	if out.CertNotAfter > 0 {
		resp.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{{NotAfter: time.Unix(out.CertNotAfter, 0)}}}
	}
	return resp, nil
}
