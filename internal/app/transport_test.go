package app

import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A site that cannot be reached names the reason: a refused connection, an unknown name, a
// certificate that is not accepted, a connection that breaks off.
func TestTransportReason(t *testing.T) {
	client := &http.Client{Timeout: 3 * time.Second}
	get := func(url string) error {
		resp, err := client.Get(url)
		if err == nil {
			resp.Body.Close()
		}
		return err
	}
	// A port nobody listens on.
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	closed := l.Addr().String()
	l.Close()
	if got := transportReason(get("http://" + closed + "/")); got != "@command.unreachable_refused" {
		t.Fatalf("refused: %s", got)
	}
	if got := transportReason(get("http://site.invalid/")); got != "@command.unreachable_dns" {
		t.Fatalf("name: %s", got)
	}
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer tlsSrv.Close()
	if got := transportReason(get(tlsSrv.URL)); got != "@command.unreachable_cert" {
		t.Fatalf("certificate: %s", got)
	}
	// A server that accepts and closes again at once.
	rl, _ := net.Listen("tcp", "127.0.0.1:0")
	defer rl.Close()
	go func() {
		for {
			c, err := rl.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	for i := 0; i < 20; i++ {
		err := get("http://" + rl.Addr().String() + "/")
		if got := transportReason(err); got != "@command.unreachable_reset" {
			t.Fatalf("broken off: %s (%v)", got, err)
		}
	}
}
