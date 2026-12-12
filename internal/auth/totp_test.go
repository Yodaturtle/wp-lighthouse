package auth

import (
	"encoding/base32"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestTOTPVectorsFromRFC6238(t *testing.T) {
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("12345678901234567890"))
	for at, want := range map[int64]string{59: "287082", 1111111109: "081804", 1111111111: "050471", 1234567890: "005924", 2000000000: "279037", 20000000000: "353130"} {
		got, err := TOTPCode(secret, time.Unix(at, 0))
		if err != nil || got != want {
			t.Errorf("code at %d = %s (%v), want %s", at, got, err, want)
		}
	}
}

func TestVerifyTOTP(t *testing.T) {
	secret, uri, err := NewTOTPKey("Lighthouse Test", "admin")
	if err != nil || len(secret) != 32 || strings.ContainsAny(secret, "=018") {
		t.Fatalf("unexpected secret %q (%v)", secret, err)
	}
	if other, _, _ := NewTOTPKey("Lighthouse Test", "admin"); other == secret {
		t.Fatal("two keys share a secret")
	}
	now := time.Unix(1700000000, 0)
	code, _ := TOTPCode(secret, now)
	step, ok := VerifyTOTP(secret, code, now)
	if !ok || step != now.Unix()/30 {
		t.Fatalf("current code rejected")
	}
	if _, ok := VerifyTOTP(strings.ToLower(secret), " "+code[:3]+" "+code[3:]+" ", now); !ok {
		t.Fatal("formatting of secret or code matters")
	}
	// One period of drift is tolerated, more is not.
	if s, ok := VerifyTOTP(secret, code, now.Add(30*time.Second)); !ok || s != step {
		t.Fatal("code of the previous period rejected")
	}
	if _, ok := VerifyTOTP(secret, code, now.Add(-30*time.Second)); !ok {
		t.Fatal("code of the next period rejected")
	}
	if _, ok := VerifyTOTP(secret, code, now.Add(90*time.Second)); ok {
		t.Fatal("stale code accepted")
	}
	for _, bad := range []string{"", "12345", "1234567", "abcdef", "000000 1"} {
		if _, ok := VerifyTOTP(secret, bad, now); ok && bad != code {
			t.Fatalf("accepted %q", bad)
		}
	}
	if _, ok := VerifyTOTP("not base32!", code, now); ok {
		t.Fatal("invalid secret accepted")
	}
	if _, ok := VerifyTOTP("", "000000", now); ok {
		t.Fatal("empty secret accepted")
	}
	u, err := url.Parse(uri)
	q := u.Query()
	if err != nil || u.Scheme != "otpauth" || u.Host != "totp" || u.Path != "/Lighthouse Test:admin" || q.Get("secret") != secret ||
		q.Get("issuer") != "Lighthouse Test" || q.Get("digits") != "6" || q.Get("period") != "30" || q.Get("algorithm") != "SHA1" {
		t.Fatalf("uri: %s", uri)
	}
}
