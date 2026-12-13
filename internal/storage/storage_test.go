package storage

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pkg/sftp"
	"github.com/rclone/gofakes3"
	"github.com/rclone/gofakes3/s3mem"
	"golang.org/x/crypto/ssh"
	"golang.org/x/net/webdav"

	"lighthouse/internal/objstore"
)

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// exercise runs a backend through what the object store does with it.
func exercise(t *testing.T, b objstore.Backend, written func()) {
	t.Helper()
	ctx := context.Background()
	if err := b.(*Backend).Test(ctx, "wp-lighthouse"); err != nil {
		t.Fatalf("test: %v", err)
	}
	st := objstore.Store{B: b, Prefix: "wp-lighthouse/inst/site"}
	key := make([]byte, objstore.KeySize)
	rand.Read(key)
	big := make([]byte, 3<<20)
	rand.Read(big)
	for _, content := range [][]byte{[]byte("<?php echo 1;"), big} {
		h := sum(content)
		if _, err := st.PutObject(ctx, h, key, bytes.NewReader(content)); err != nil {
			t.Fatalf("put: %v", err)
		}
		if _, ok := st.StoredSize(ctx, h, true); !ok {
			t.Fatal("not there")
		}
		rc, err := st.OpenObject(ctx, h, true, key, int64(len(content)))
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(rc)
		rc.Close()
		if err != nil || !bytes.Equal(got, content) {
			t.Fatalf("read back: %v", err)
		}
	}
	var listed []string
	if err := st.ListObjects(ctx, true, func(h string, _ int64) error { listed = append(listed, h); return nil }); err != nil || len(listed) != 2 {
		t.Fatalf("list: %v %v", listed, err)
	}
	if err := st.RemoveObject(ctx, listed[0], true); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.StoredSize(ctx, listed[0], true); ok {
		t.Fatal("still there")
	}
	if err := st.RemoveObject(ctx, listed[0], true); err != nil {
		t.Fatal("removing a missing object", err)
	}
	if _, err := st.OpenManifest(ctx, "missing", key); !objstore.Missing(err) {
		t.Fatalf("missing manifest: %v", err)
	}
	if err := b.List(ctx, "nothing/here", func(string, int64) error { return nil }); err != nil {
		t.Fatalf("list of a missing folder: %v", err)
	}
	if written != nil {
		written()
	}
	if err := b.(*Backend).RemoveAll(ctx, "wp-lighthouse/inst"); err != nil {
		t.Fatal("remove all:", err)
	}
	left := 0
	b.List(ctx, "wp-lighthouse", func(string, int64) error { left++; return nil })
	if left != 0 {
		t.Fatal("left after removing:", left)
	}
	if err := b.(*Backend).RemoveAll(ctx, "wp-lighthouse/inst"); err != nil {
		t.Fatal("removing a missing folder:", err)
	}
}

func TestTokenSaver(t *testing.T) {
	var saved string
	ts := &tokenSaver{values: map[string]string{"token": "old"}, save: func(v string) { saved = v }}
	ts.Set("other", "x")
	if saved != "" {
		t.Fatal("saved without a token")
	}
	ts.Set("token", `{"access_token":"new"}`)
	if v, _ := ts.Get("token"); saved != `{"access_token":"new"}` || v != saved {
		t.Fatal(saved, v)
	}
}

func TestWebDAV(t *testing.T) {
	h := &webdav.Handler{FileSystem: webdav.NewMemFS(), LockSystem: webdav.NewMemLS()}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "nc" || p != "geheim" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()
	cfg := Config{Kind: WebDAV, URL: srv.URL, Vendor: "other", User: "nc", Folder: "backups"}
	if b, err := Open(context.Background(), cfg, Secrets{Password: "falsch"}, nil); err == nil && b.Test(context.Background(), "x") == nil {
		t.Fatal("wrong password accepted")
	}
	b, err := Open(context.Background(), cfg, Secrets{Password: "geheim"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	exercise(t, b, nil)
}

func TestS3(t *testing.T) {
	backend := s3mem.New()
	faker := gofakes3.New(backend)
	srv := httptest.NewServer(faker.Server())
	defer srv.Close()
	if err := backend.CreateBucket(context.Background(), "sicherungen"); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Kind: S3, Provider: "Other", Endpoint: srv.URL, Region: "us-east-1", Bucket: "sicherungen", AccessKey: "AKIA", Folder: "lh"}
	b, err := Open(context.Background(), cfg, Secrets{SecretKey: "secret"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	exercise(t, b, nil)
}

// sftpServer serves a folder over SFTP to user "nas" with password "geheim".
func sftpServer(t *testing.T, root string) (int, ssh.PublicKey) {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
		if c.User() == "nas" && string(pass) == "geheim" {
			return nil, nil
		}
		return nil, errors.New("denied")
	}}
	cfg.AddHostKey(signer)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			nc, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				_, chans, reqs, err := ssh.NewServerConn(nc, cfg)
				if err != nil {
					nc.Close()
					return
				}
				go ssh.DiscardRequests(reqs)
				for nch := range chans {
					if nch.ChannelType() != "session" {
						nch.Reject(ssh.UnknownChannelType, "")
						continue
					}
					ch, in, err := nch.Accept()
					if err != nil {
						continue
					}
					go func() {
						for req := range in {
							ok := req.Type == "subsystem" && len(req.Payload) > 4 && string(req.Payload[4:]) == "sftp"
							req.Reply(ok, nil)
							if ok {
								srv, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(root))
								if err == nil {
									srv.Serve()
									srv.Close()
								}
								ch.Close()
							}
						}
					}()
				}
			}()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port, signer.PublicKey()
}

func TestSFTP(t *testing.T) {
	root := t.TempDir()
	port, pub := sftpServer(t, root)
	key, fp, err := HostKey(context.Background(), "127.0.0.1", port)
	if err != nil || fp != ssh.FingerprintSHA256(pub) || Fingerprint(key) != fp {
		t.Fatalf("host key: %q %q %v", key, fp, err)
	}
	cfg := Config{Kind: SFTP, Host: "127.0.0.1", Port: port, User: "nas", HostKey: key, Folder: "backups"}
	b, err := Open(context.Background(), cfg, Secrets{Password: "geheim"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	exercise(t, b, func() {
		if _, err := os.Stat(filepath.Join(root, "backups", "wp-lighthouse", "inst", "site", "objects")); err != nil {
			t.Fatal("objects not below the folder:", err)
		}
	})
	// Another key than the pinned one is refused.
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	otherPub, _ := ssh.NewPublicKey(other.Public())
	cfg.HostKey = otherPub.Type() + " " + base64.StdEncoding.EncodeToString(otherPub.Marshal())
	if b, err := Open(context.Background(), cfg, Secrets{Password: "geheim"}, nil); err == nil && b.Test(context.Background(), "x") == nil {
		t.Fatal("another host key accepted")
	}
}

func TestCheck(t *testing.T) {
	cases := []struct {
		c    Config
		s    Secrets
		want string
	}{
		{Config{Kind: WebDAV, URL: "ftp://x", Vendor: "other"}, Secrets{}, "url"},
		{Config{Kind: WebDAV, URL: "https://u:p@x", Vendor: "other"}, Secrets{}, "url"},
		{Config{Kind: WebDAV, URL: "https://cloud.example/remote.php/dav/files/a", Vendor: "nextcloud", Folder: "../x"}, Secrets{}, "folder"},
		{Config{Kind: SFTP, Host: "a b", User: "u"}, Secrets{Password: "p"}, "host"},
		{Config{Kind: SFTP, Host: "nas.example", User: "u"}, Secrets{}, "password"},
		{Config{Kind: S3, Provider: "Other", Bucket: "b"}, Secrets{SecretKey: "s"}, "access_key"},
		{Config{Kind: Drive, ClientID: "x"}, Secrets{}, "client_id"},
		{Config{Kind: "ftp"}, Secrets{}, "kind"},
		{Config{Kind: WebDAV, URL: "https://cloud.example/remote.php/dav/files/a", Vendor: "nextcloud", Folder: "lighthouse/backups"}, Secrets{}, ""},
	}
	for _, c := range cases {
		if got := Check(c.c, c.s); got != c.want {
			t.Errorf("%+v: %q, want %q", c.c, got, c.want)
		}
	}
	// SFTP needs a pinned key; a backend of a provider needs a token.
	if _, err := Open(context.Background(), Config{Kind: SFTP, Host: "127.0.0.1", User: "u"}, Secrets{Password: "p"}, nil); err == nil {
		t.Fatal("sftp without host key")
	}
	if _, err := Open(context.Background(), Config{Kind: Dropbox, ClientID: "x"}, Secrets{ClientSecret: "y"}, nil); err == nil {
		t.Fatal("dropbox without token")
	}
}

func TestOAuthConfig(t *testing.T) {
	cfg, _, err := OAuthConfig(Config{Kind: OneDrive, ClientID: "id", Tenant: "contoso.onmicrosoft.com"}, "s", "https://lh.example/api/storages/oauth/callback")
	if err != nil || !strings.Contains(cfg.Endpoint.AuthURL, "/contoso.onmicrosoft.com/oauth2/v2.0/authorize") {
		t.Fatal(cfg, err)
	}
	if _, _, err := OAuthConfig(Config{Kind: OneDrive, ClientID: "id", Tenant: "x/../y"}, "s", ""); err == nil {
		t.Fatal("tenant with a path")
	}
	cfg, _, _ = OAuthConfig(Config{Kind: Drive, ClientID: "id"}, "s", "")
	if len(cfg.Scopes) != 1 || !strings.HasSuffix(cfg.Scopes[0], "drive.file") {
		t.Fatal(cfg.Scopes)
	}
}

func TestHostKeyOfAServerWithoutSSH(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	go func() {
		c, err := l.Accept()
		if err == nil {
			c.Write([]byte("HTTP/1.0 400 Bad\r\n\r\n"))
			c.Close()
		}
	}()
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	if _, _, err := HostKey(context.Background(), "127.0.0.1", port); err == nil {
		t.Fatal("a key from a server without SSH")
	}
}
