package app

import (
	"net"
	"testing"

	"lighthouse/internal/config"
)

func TestSourceAddresses(t *testing.T) {
	a := &App{Cfg: &config.Config{}}
	refused := []string{"127.0.0.1", "::1", "169.254.169.254", "fe80::1", "0.0.0.0", "224.0.0.1", "10.1.2.3", "192.168.1.10", "172.16.0.5", "100.64.0.1", "fd00::1"}
	for _, ip := range refused {
		if a.sourceAddressAllowed(net.ParseIP(ip)) {
			t.Fatalf("%s allowed", ip)
		}
	}
	if a.sourceAddressAllowed(nil) {
		t.Fatal("unknown address allowed")
	}
	for _, ip := range []string{"93.184.216.34", "2606:2800:220:1::1"} {
		if !a.sourceAddressAllowed(net.ParseIP(ip)) {
			t.Fatalf("%s refused", ip)
		}
	}
	a.Cfg.SourcesAllowPrivate = true
	if !a.sourceAddressAllowed(net.ParseIP("10.1.2.3")) || !a.sourceAddressAllowed(net.ParseIP("100.64.0.1")) {
		t.Fatal("private network refused although allowed")
	}
	if a.sourceAddressAllowed(net.ParseIP("127.0.0.1")) || a.sourceAddressAllowed(net.ParseIP("169.254.169.254")) {
		t.Fatal("own machine or link-local allowed")
	}
}

func TestSafePathPart(t *testing.T) {
	for _, s := range []string{"demo-plugin", "demo-plugin-1.2.3.zip", "a.b_c"} {
		if !safePathPart(s) {
			t.Fatalf("%q refused", s)
		}
	}
	for _, s := range []string{"", "..", "a..b", "../x", "a/b", `a\b`, "a\x00b", "/abs"} {
		if safePathPart(s) {
			t.Fatalf("%q allowed", s)
		}
	}
}
