package auth

import (
	"strings"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

// Time-based one-time passwords as in RFC 6238: HMAC-SHA1, six digits, 30 seconds.
// These are the parameters every authenticator app supports. The codes themselves are
// computed and compared by the otp library; this file only adds the window of accepted
// time steps, because the caller needs the step to refuse a code that was used before.
const totpPeriod = 30

var totpOptions = totp.ValidateOpts{Period: totpPeriod, Skew: 0, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1}

// NewTOTPKey creates a random secret and the address an authenticator app reads from a QR code.
func NewTOTPKey(issuer, account string) (secret, uri string, err error) {
	key, err := totp.Generate(totp.GenerateOpts{
		Issuer: issuer, AccountName: account, Period: totpPeriod, SecretSize: 20, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1,
	})
	if err != nil {
		return "", "", err
	}
	return key.Secret(), key.URL(), nil
}

// TOTPCode returns the code that is valid at the given time.
func TOTPCode(secret string, at time.Time) (string, error) {
	if strings.TrimSpace(secret) == "" {
		return "", otp.ErrValidateSecretInvalidBase32
	}
	return totp.GenerateCodeCustom(secret, at, totpOptions)
}

// VerifyTOTP checks a code against the secret, tolerating one period of clock drift in
// either direction. It returns the time step the code belongs to, so the caller can
// refuse a code that was already used.
func VerifyTOTP(secret, code string, at time.Time) (int64, bool) {
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	// An empty secret would still be a valid HMAC key; it never belongs to an account.
	if strings.TrimSpace(secret) == "" || len(code) != otp.DigitsSix.Length() {
		return 0, false
	}
	for _, drift := range []int64{0, -1, 1} {
		t := at.Add(time.Duration(drift*totpPeriod) * time.Second)
		if ok, err := totp.ValidateCustom(code, secret, t, totpOptions); err == nil && ok {
			return t.Unix() / totpPeriod, true
		}
	}
	return 0, false
}
