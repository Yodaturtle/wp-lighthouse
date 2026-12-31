package gateway

import (
	"crypto/sha256"
	"encoding/hex"
	"net"
	"regexp"
	"slices"
	"strings"
)

// The list of allowed targets has two parts. Lighthouse keeps the list of its sites and hands it
// over; the gateway holds it in memory and asks for it again after a restart. LIGHTHOUSE_GATEWAY_ALLOW
// is the limit of the container: where it is set, nothing outside it is reached, whatever
// Lighthouse asks for. Without it the gateway serves the list of Lighthouse, but never an
// address of an internal network.

// MaxAllow bounds the list Lighthouse hands over.
const MaxAllow = 1000

// allowEntry is a host name, an ending like ".example.org" or an IP address.
var allowEntry = regexp.MustCompile(`^\.?[a-z0-9_]([a-z0-9_-]*[a-z0-9_])?(\.[a-z0-9_]([a-z0-9_-]*[a-z0-9_])?)*$`)

// ValidAllow reports whether an entry can stand in a list of allowed targets. An ending needs
// two parts at least: a whole top-level domain is no list.
func ValidAllow(entry string) bool {
	if net.ParseIP(entry) != nil {
		return true
	}
	if len(entry) > 253 || !allowEntry.MatchString(entry) {
		return false
	}
	return !strings.HasPrefix(entry, ".") || strings.Count(entry, ".") > 1
}

// NormalAllow brings a list into its one form: lower case, sorted, each entry once.
func NormalAllow(list []string) []string {
	out := make([]string, 0, len(list))
	for _, e := range list {
		if e = strings.ToLower(strings.TrimSpace(e)); e != "" {
			out = append(out, e)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// AllowRev names the content of a normalised list.
func AllowRev(list []string) string {
	sum := sha256.Sum256([]byte("allow\n" + strings.Join(list, "\n")))
	return hex.EncodeToString(sum[:16])
}

// allowList is what Lighthouse hands over with /allow.
type allowList struct {
	Allow []string `json:"allow"`
}

// takeAllow stores the list of Lighthouse; a list with an entry that is none is refused whole.
func (h *Handler) takeAllow(in allowList) Response {
	list := NormalAllow(in.Allow)
	if len(list) > MaxAllow {
		return Response{Error: KindOther, Detail: "list too long"}
	}
	for _, e := range list {
		if !ValidAllow(e) {
			return Response{Error: KindOther, Detail: "invalid entry: " + trim(e, 100)}
		}
	}
	h.mu.Lock()
	h.managed, h.managedRev = list, AllowRev(list)
	h.mu.Unlock()
	h.Log.Info("gateway allow list received", "entries", len(list))
	return Response{Managed: true, AllowRev: AllowRev(list)}
}

// refusal says why a host is not reached, empty when it is. rev names the list Lighthouse goes
// by: with another one than held here, it has to hand its list over first.
func (h *Handler) refusal(host, rev string) string {
	h.mu.Lock()
	managed, held := h.managed, h.managedRev
	h.mu.Unlock()
	limited := len(h.Allow) > 0
	switch {
	case limited && !h.allowed(host):
		return KindRefusedByGateway
	case rev != "" && rev != held:
		return KindStaleAllow
	case held == "" && !limited:
		return KindNoAllowList
	case held != "" && !Allows(managed, host):
		return KindRefusedByGateway
	}
	return ""
}

// internalNets are address ranges that do not belong to the public internet, besides those the
// net package names itself.
var internalNets = func() []*net.IPNet {
	var out []*net.IPNet
	for _, cidr := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "198.18.0.0/15", "240.0.0.0/4", "64:ff9b:1::/48", "2002::/16", "fec0::/10"} {
		_, n, _ := net.ParseCIDR(cidr)
		out = append(out, n)
	}
	return out
}()

// internalAddress reports whether an address belongs to an internal network.
func internalAddress(ip net.IP) bool {
	// An IPv4 address behind the well-known prefix of address translation counts as itself.
	if ip16 := ip.To16(); ip.To4() == nil && ip16 != nil && strings.HasPrefix(string(ip16), "\x00\x64\xff\x9b\x00\x00\x00\x00\x00\x00\x00\x00") {
		ip = net.IP(ip16[12:])
	}
	if ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	for _, n := range internalNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}
