package app

import (
	"lighthouse/internal/lang"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestProbeErrorNamesRefusedConnections(t *testing.T) {
	// A port nobody listens on refuses the connection.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	client := &http.Client{Timeout: 5 * time.Second}
	_, err = client.Get("http://" + addr + "/")
	if err == nil {
		t.Fatal("closed port answered")
	}
	if got := lang.Render(probeError(err)); got != "Verbindung abgelehnt ("+addr+")" {
		t.Fatalf("message: %q", got)
	}
	// A name that does not resolve stays a problem of the name.
	_, err = client.Get("http://gibt-es-nicht.invalid/")
	if got := lang.Render(probeError(err)); err == nil || strings.Contains(got, "abgelehnt") {
		t.Fatalf("message for an unknown name: %q", got)
	}
}
