package app

import (
	"errors"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/idna"
)

// PairingLifetime is how long a pairing package can be used.
const PairingLifetime = 30 * time.Minute

// hostnamePattern accepts DNS names (also internationalised ones in their ASCII form) and IPv4 addresses.
var hostnamePattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*$`)

func validHost(u *url.URL) bool {
	host := u.Hostname()
	if strings.Contains(u.Host, "[") {
		return net.ParseIP(host) != nil
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	return hostnamePattern.MatchString(host)
}

func parseHTTPURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return nil, errors.New("invalid url")
	}
	if err := asciiHost(u); err != nil || !validHost(u) {
		return nil, errors.New("invalid url")
	}
	u.Fragment, u.RawQuery = "", ""
	return u, nil
}

// asciiHost brings an internationalised domain name (bücher.example) into the form
// used on the wire (xn--…). Addresses are stored that way, so every comparison and every
// request sees one spelling; the interface shows the readable one.
func asciiHost(u *url.URL) error {
	host := u.Hostname()
	if isASCII(host) {
		return nil
	}
	ascii, err := idna.Lookup.ToASCII(host)
	if err != nil {
		return err
	}
	if port := u.Port(); port != "" {
		ascii += ":" + port
	}
	u.Host = ascii
	return nil
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func parseHTTPURLKeepQuery(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return nil, errors.New("invalid url")
	}
	u.Fragment = ""
	return u, nil
}

// webLink returns an address taken from outside (an advisory, a report) if it is an ordinary
// web address, and nothing otherwise, so that the interface never offers a link of another kind.
func webLink(raw string) string {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || len(raw) > 2000 {
		return ""
	}
	return raw
}
