// Package smtptest provides a minimal SMTP server for tests.
package smtptest

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"io"
	"math/big"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"strings"
	"sync"
	"time"
)

// Message is a mail received by the server.
type Message struct {
	From    string
	To      []string
	Subject string
	Body    string
	Raw     string
	TLS     bool
	User    string
	// Header holds the parsed header fields of the message.
	Header mail.Header
}

// Options change the behaviour of the server.
type Options struct {
	User, Password string // when set, AUTH is required
	OAuthToken     string // when set, AUTH XOAUTH2 with this bearer token is required for User
	LoginOnly      bool   // offer only the LOGIN mechanism
	NoStartTLS     bool   // do not announce STARTTLS
	RejectRcpt     string // recipient that is refused
}

// Server is a fake mail server listening on 127.0.0.1.
type Server struct {
	Host string
	Port int
	// Roots trusts the certificate of the server.
	Roots *x509.CertPool

	opts     Options
	implicit bool
	cert     tls.Certificate
	ln       net.Listener
	mu       sync.Mutex
	messages []Message
}

// New starts a server. With implicit set, connections use TLS from the first byte.
func New(implicit bool) (*Server, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA: true, BasicConstraintsValid: true, DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	leaf, _ := x509.ParseCertificate(der)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &Server{Host: "localhost", Port: ln.Addr().(*net.TCPAddr).Port, Roots: x509.NewCertPool(), implicit: implicit, ln: ln,
		cert: tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}}
	s.Roots.AddCert(leaf)
	go s.serve()
	return s, nil
}

// Set changes the options; it applies to connections accepted afterwards.
func (s *Server) Set(change func(*Options)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(&s.opts)
}

// Certificate returns the short-lived certificate of the server, valid for localhost and 127.0.0.1.
func (s *Server) Certificate() tls.Certificate { return s.cert }

// Close stops the server.
func (s *Server) Close() { s.ln.Close() }

// Messages returns the mails received so far.
func (s *Server) Messages() []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Message(nil), s.messages...)
}

// Wait blocks until n messages have arrived or the timeout passed.
func (s *Server) Wait(n int, timeout time.Duration) []Message {
	end := time.Now().Add(timeout)
	for {
		if msgs := s.Messages(); len(msgs) >= n || time.Now().After(end) {
			return msgs
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (s *Server) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handle(conn)
	}
}

func (s *Server) handle(conn net.Conn) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(20 * time.Second))
	secure := false
	if s.implicit {
		conn = tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{s.cert}})
		secure = true
	}
	s.mu.Lock()
	o := s.opts
	s.mu.Unlock()
	r := bufio.NewReader(conn)
	say := func(line string) { io.WriteString(conn, line+"\r\n") }
	say("220 localhost ESMTP")
	msg := Message{}
	authed := o.User == "" && o.OAuthToken == ""
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
			ext := []string{"localhost"}
			if !secure && !o.NoStartTLS {
				ext = append(ext, "STARTTLS")
			}
			if o.OAuthToken != "" {
				ext = append(ext, "AUTH XOAUTH2")
			} else if o.User != "" {
				if o.LoginOnly {
					ext = append(ext, "AUTH LOGIN")
				} else {
					ext = append(ext, "AUTH PLAIN LOGIN")
				}
			}
			for i, e := range ext {
				if i == len(ext)-1 {
					say("250 " + e)
				} else {
					say("250-" + e)
				}
			}
		case upper == "STARTTLS":
			say("220 go ahead")
			tc := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{s.cert}})
			if err := tc.Handshake(); err != nil {
				return
			}
			conn, r, secure = tc, bufio.NewReader(tc), true
		case strings.HasPrefix(upper, "AUTH XOAUTH2"):
			raw, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(line[len("AUTH XOAUTH2"):]))
			want := "user=" + o.User + "\x01auth=Bearer " + o.OAuthToken + "\x01\x01"
			if o.OAuthToken != "" && string(raw) == want {
				authed, msg.User = true, o.User
				say("235 ok")
			} else {
				say("535 authentication failed")
			}
		case strings.HasPrefix(upper, "AUTH PLAIN"):
			raw, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(line[len("AUTH PLAIN"):]))
			parts := strings.Split(string(raw), "\x00")
			if len(parts) == 3 && parts[1] == o.User && parts[2] == o.Password {
				authed, msg.User = true, parts[1]
				say("235 ok")
			} else {
				say("535 authentication failed")
			}
		case upper == "AUTH LOGIN":
			say("334 " + base64.StdEncoding.EncodeToString([]byte("Username:")))
			u, _ := r.ReadString('\n')
			say("334 " + base64.StdEncoding.EncodeToString([]byte("Password:")))
			p, _ := r.ReadString('\n')
			user, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(u))
			pass, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(p))
			if string(user) == o.User && string(pass) == o.Password {
				authed, msg.User = true, string(user)
				say("235 ok")
			} else {
				say("535 authentication failed")
			}
		case strings.HasPrefix(upper, "MAIL FROM:"):
			if !authed {
				say("530 authentication required")
				continue
			}
			msg.From = strings.Trim(strings.Fields(line[len("MAIL FROM:"):])[0], "<>")
			say("250 ok")
		case strings.HasPrefix(upper, "RCPT TO:"):
			to := strings.Trim(strings.TrimSpace(line[len("RCPT TO:"):]), "<>")
			if o.RejectRcpt != "" && to == o.RejectRcpt {
				say("550 no such user")
				continue
			}
			msg.To = append(msg.To, to)
			say("250 ok")
		case upper == "DATA":
			say("354 end with .")
			var data strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if strings.TrimRight(l, "\r\n") == "." {
					break
				}
				data.WriteString(strings.TrimPrefix(l, "."))
			}
			msg.Raw, msg.TLS = data.String(), secure
			if parsed, err := mail.ReadMessage(strings.NewReader(msg.Raw)); err == nil {
				msg.Subject, _ = new(mime.WordDecoder).DecodeHeader(parsed.Header.Get("Subject"))
				msg.Header = parsed.Header
				body, _ := io.ReadAll(parsed.Body)
				switch strings.ToLower(parsed.Header.Get("Content-Transfer-Encoding")) {
				case "base64":
					if decoded, err := base64.StdEncoding.DecodeString(strings.NewReplacer("\r", "", "\n", "").Replace(string(body))); err == nil {
						body = decoded
					}
				case "quoted-printable":
					if decoded, err := io.ReadAll(quotedprintable.NewReader(strings.NewReader(string(body)))); err == nil {
						body = decoded
					}
				}
				msg.Body = strings.ReplaceAll(string(body), "\r\n", "\n")
			}
			s.mu.Lock()
			s.messages = append(s.messages, msg)
			s.mu.Unlock()
			msg = Message{User: msg.User}
			say("250 queued")
		case upper == "QUIT":
			say("221 bye")
			return
		case upper == "RSET", upper == "NOOP":
			say("250 ok")
		default:
			say("502 not implemented")
		}
	}
}
