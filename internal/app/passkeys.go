package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"lighthouse/internal/lang"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"lighthouse/internal/keys"
	"lighthouse/internal/store"
)

// Passkeys are an additional way for local accounts to sign in: a key pair held by a device
// or password manager, bound to the address of this instance and released only after the
// device has verified its user. Such a sign-in therefore stands for password and second factor.

const (
	// MaxPasskeys per account.
	MaxPasskeys = 10
	// ceremonyTime is how long a challenge may be answered. The sign-in page keeps one open
	// for the password manager and renews it in time.
	ceremonyTime = 10 * time.Minute

	ceremonyRegister = "register"
	ceremonyLogin    = "login"
	ceremonyConfirm  = "confirm"
	// ceremonySecond: the passkey asked for after the password of an account that has one.
	ceremonySecond = "second"
)

var errPasskey = Fail(http.StatusUnauthorized, "PASSKEY_FAILED", "errors.passkey_login_failed")

// relyingParty derives what passkeys are bound to from the address of the instance.
func (a *App) relyingParty() (*webauthn.WebAuthn, error) {
	unavailable := Fail(http.StatusConflict, "PASSKEYS_UNAVAILABLE", "errors.passkey_needs_domain")
	u, err := url.Parse(a.BaseURL())
	if err != nil || u.Hostname() == "" || net.ParseIP(u.Hostname()) != nil {
		return nil, unavailable
	}
	name := "WP Lighthouse"
	if app := strings.TrimSpace(a.AppName()); app != "" && app != name {
		name += " – " + app
	}
	w, err := webauthn.New(&webauthn.Config{RPID: u.Hostname(), RPDisplayName: name, RPOrigins: []string{u.Scheme + "://" + u.Host}})
	if err != nil {
		return nil, unavailable
	}
	return w, nil
}

// PasskeysAvailable reports whether passkeys can be used with this instance at all.
func (a *App) PasskeysAvailable() bool {
	_, err := a.relyingParty()
	return err == nil && a.LocalLoginEnabled()
}

// passkeyUser is a local account as authenticators see it.
type passkeyUser struct {
	user   store.User
	handle []byte
	creds  []webauthn.Credential
}

func (u passkeyUser) WebAuthnID() []byte                         { return u.handle }
func (u passkeyUser) WebAuthnName() string                       { return u.user.Username }
func (u passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }
func (u passkeyUser) WebAuthnDisplayName() string {
	if u.user.DisplayName != "" {
		return u.user.DisplayName
	}
	return u.user.Username
}

func credentialKey(id []byte) string { return base64.RawURLEncoding.EncodeToString(id) }

func (a *App) passkeyUser(user store.User, create bool) (passkeyUser, error) {
	handle := a.Store.WebAuthnHandle(user.ID)
	if handle == "" && create {
		// A random handle: authenticators store it, so it must not say anything about the account.
		if err := a.Store.SetWebAuthnHandle(user.ID, keys.RandomToken(24)); err != nil {
			return passkeyUser{}, err
		}
		handle = a.Store.WebAuthnHandle(user.ID)
	}
	out := passkeyUser{user: user, handle: []byte(handle)}
	list, err := a.Store.Passkeys(user.ID)
	if err != nil {
		return out, err
	}
	for _, p := range list {
		var c webauthn.Credential
		if json.Unmarshal([]byte(p.Credential), &c) == nil {
			out.creds = append(out.creds, c)
		}
	}
	return out, nil
}

func (a *App) saveCeremony(kind string, userID int64, session *webauthn.SessionData) (string, error) {
	raw, err := json.Marshal(session)
	if err != nil {
		return "", err
	}
	id := keys.RandomToken(24)
	return id, a.Store.SaveCeremony(id, kind, userID, string(raw), a.Clock().Add(ceremonyTime).Unix())
}

func (a *App) takeCeremony(id, kind string) (int64, webauthn.SessionData, error) {
	var session webauthn.SessionData
	userID, raw, err := a.Store.TakeCeremony(id, kind)
	if err != nil || json.Unmarshal([]byte(raw), &session) != nil {
		return 0, session, Fail(http.StatusConflict, "PASSKEY_EXPIRED", "errors.ceremony_expired")
	}
	return userID, session, nil
}

// PasskeyRegisterStart begins adding a passkey to a local account. The passkey is created as
// a discoverable one, so signing in later needs no user name, and the device verifies its user.
func (a *App) PasskeyRegisterStart(user store.User) (string, *protocol.CredentialCreation, error) {
	w, err := a.relyingParty()
	if err != nil {
		return "", nil, err
	}
	if user.Kind != "local" {
		return "", nil, Invalid("errors.passkey_central_account")
	}
	pu, err := a.passkeyUser(user, true)
	if err != nil {
		return "", nil, err
	}
	if len(pu.creds) >= MaxPasskeys {
		return "", nil, InvalidP("errors.passkeys_too_many", lang.Params{"max": MaxPasskeys})
	}
	var exclude []protocol.CredentialDescriptor
	for _, c := range pu.creds {
		exclude = append(exclude, c.Descriptor())
	}
	options, session, err := w.BeginRegistration(pu,
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			ResidentKey: protocol.ResidentKeyRequirementRequired, RequireResidentKey: protocol.ResidentKeyRequired(),
			UserVerification: protocol.VerificationRequired,
		}),
		webauthn.WithConveyancePreference(protocol.PreferNoAttestation),
		webauthn.WithExclusions(exclude))
	if err != nil {
		return "", nil, err
	}
	id, err := a.saveCeremony(ceremonyRegister, user.ID, session)
	return id, options, err
}

// PasskeyRegisterFinish verifies what the device created and stores the passkey.
func (a *App) PasskeyRegisterFinish(user store.User, ceremony, name string, response []byte) error {
	w, err := a.relyingParty()
	if err != nil {
		return err
	}
	userID, session, err := a.takeCeremony(ceremony, ceremonyRegister)
	if err != nil {
		return err
	}
	if userID != user.ID {
		return Invalid("errors.passkey_other_account")
	}
	pu, err := a.passkeyUser(user, false)
	if err != nil {
		return err
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(response)
	if err != nil {
		return Invalid("errors.passkey_unreadable")
	}
	cred, err := w.CreateCredential(pu, session, parsed)
	if err != nil {
		return Invalid("errors.passkey_rejected")
	}
	if !cred.Flags.UserVerified {
		return Invalid("errors.passkey_no_user_verification")
	}
	raw, err := json.Marshal(cred)
	if err != nil {
		return err
	}
	name = truncateText(strings.TrimSpace(name), 60)
	if name == "" {
		name = lang.T("passkeys.default_name", lang.Params{"date": lang.Date(a.Clock())})
	}
	if err := a.Store.AddPasskey(store.Passkey{UserID: user.ID, CredentialID: credentialKey(cred.ID), Name: name, Credential: string(raw)}); err != nil {
		return Invalid("errors.passkey_exists")
	}
	return nil
}

// PasskeyLoginStart opens a sign-in that names no account: the device or password manager
// offers the passkeys it holds for this instance.
func (a *App) PasskeyLoginStart() (string, *protocol.CredentialAssertion, error) {
	w, err := a.relyingParty()
	if err != nil {
		return "", nil, err
	}
	options, session, err := w.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return "", nil, err
	}
	id, err := a.saveCeremony(ceremonyLogin, 0, session)
	return id, options, err
}

// PasskeyLoginFinish verifies the signature and returns the account it belongs to.
func (a *App) PasskeyLoginFinish(ctx context.Context, ceremony string, response []byte) (store.User, error) {
	w, err := a.relyingParty()
	if err != nil {
		return store.User{}, err
	}
	_, session, err := a.takeCeremony(ceremony, ceremonyLogin)
	if err != nil {
		return store.User{}, err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(response)
	if err != nil {
		return store.User{}, errPasskey
	}
	var found store.User
	handler := func(rawID, userHandle []byte) (webauthn.User, error) {
		user, err := a.Store.LocalUserByHandle(string(userHandle))
		if err != nil || user.Disabled {
			return nil, errors.New("unknown account")
		}
		found = user
		return a.passkeyUser(user, false)
	}
	_, cred, err := w.ValidatePasskeyLogin(handler, session, parsed)
	if err != nil || cred == nil || !cred.Flags.UserVerified {
		return found, errPasskey
	}
	a.rememberPasskeyUse(found.ID, cred)
	return found, nil
}

// PasskeyConfirmStart asks a signed-in account to confirm a sensitive action with one of its passkeys.
func (a *App) PasskeyConfirmStart(user store.User) (string, *protocol.CredentialAssertion, error) {
	return a.passkeyAsk(user, ceremonyConfirm)
}

// PasskeySecondStart asks for a passkey of the account whose password was just verified.
func (a *App) PasskeySecondStart(user store.User) (string, *protocol.CredentialAssertion, error) {
	return a.passkeyAsk(user, ceremonySecond)
}

// PasskeySecondFinish verifies the passkey asked for after the password and returns the account
// the ceremony was started for.
func (a *App) PasskeySecondFinish(ceremony string, response []byte) (store.User, error) {
	w, err := a.relyingParty()
	if err != nil {
		return store.User{}, err
	}
	userID, session, err := a.takeCeremony(ceremony, ceremonySecond)
	if err != nil {
		return store.User{}, err
	}
	user, err := a.Store.User(userID)
	if err != nil || user.Disabled || user.Kind != "local" {
		return store.User{}, errPasskey
	}
	pu, err := a.passkeyUser(user, false)
	if err != nil {
		return user, errPasskey
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(response)
	if err != nil {
		return user, errPasskey
	}
	cred, err := w.ValidateLogin(pu, session, parsed)
	if err != nil || !cred.Flags.UserVerified {
		return user, errPasskey
	}
	a.rememberPasskeyUse(user.ID, cred)
	return user, nil
}

// HasPasskeys tells whether an account has at least one passkey.
func (a *App) HasPasskeys(userID int64) bool {
	list, err := a.Store.Passkeys(userID)
	return err == nil && len(list) > 0
}

// passkeyAsk begins asking an account for one of its passkeys.
func (a *App) passkeyAsk(user store.User, kind string) (string, *protocol.CredentialAssertion, error) {
	w, err := a.relyingParty()
	if err != nil {
		return "", nil, err
	}
	pu, err := a.passkeyUser(user, false)
	if err != nil {
		return "", nil, err
	}
	if len(pu.creds) == 0 {
		return "", nil, Invalid("errors.passkey_none")
	}
	options, session, err := w.BeginLogin(pu, webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return "", nil, err
	}
	id, err := a.saveCeremony(kind, user.ID, session)
	return id, options, err
}

// PasskeyConfirmFinish verifies the confirmation.
func (a *App) PasskeyConfirmFinish(user store.User, ceremony string, response []byte) error {
	w, err := a.relyingParty()
	if err != nil {
		return err
	}
	userID, session, err := a.takeCeremony(ceremony, ceremonyConfirm)
	if err != nil {
		return err
	}
	pu, err := a.passkeyUser(user, false)
	if err != nil || userID != user.ID {
		return errPasskey
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(response)
	if err != nil {
		return errPasskey
	}
	cred, err := w.ValidateLogin(pu, session, parsed)
	if err != nil || !cred.Flags.UserVerified {
		return errPasskey
	}
	a.rememberPasskeyUse(user.ID, cred)
	return nil
}

func (a *App) rememberPasskeyUse(userID int64, cred *webauthn.Credential) {
	if raw, err := json.Marshal(cred); err == nil {
		a.Store.UpdatePasskeyUse(userID, credentialKey(cred.ID), string(raw))
	}
}

// ---- backup codes --------------------------------------------------------------

// BackupCodeCount is how many backup codes a set holds.
const BackupCodeCount = 10

// Letters and digits that are not mistaken for each other when read from paper.
const backupAlphabet = "abcdefghjkmnpqrstuvwxyz23456789"

// NewBackupCodes replaces the backup codes of an account and returns the new ones. They are
// shown once; stored is only a hash of each. A backup code stands in for the code of the
// authenticator app, exactly once.
func (a *App) NewBackupCodes(userID int64) ([]string, error) {
	codes := make([]string, 0, BackupCodeCount)
	hashes := make([]string, 0, BackupCodeCount)
	for len(codes) < BackupCodeCount {
		code, err := randomBackupCode()
		if err != nil {
			return nil, err
		}
		codes = append(codes, code)
		hashes = append(hashes, backupHash(userID, code))
	}
	return codes, a.Store.ReplaceBackupCodes(userID, hashes)
}

// randomBackupCode draws ten characters, each with the same probability, written as two groups of five.
func randomBackupCode() (string, error) {
	limit := byte(256 - 256%len(backupAlphabet))
	var b strings.Builder
	buf := make([]byte, 1)
	for b.Len() < 11 {
		if _, err := rand.Read(buf); err != nil {
			return "", err
		}
		if buf[0] >= limit {
			continue
		}
		if b.Len() == 5 {
			b.WriteByte('-')
		}
		b.WriteByte(backupAlphabet[int(buf[0])%len(backupAlphabet)])
	}
	return b.String(), nil
}

// UseBackupCode accepts a backup code once.
func (a *App) UseBackupCode(userID int64, code string) bool {
	return a.Store.UseBackupCode(userID, backupHash(userID, code))
}

// IsBackupCode tells a backup code from the six digits of an authenticator app.
func IsBackupCode(code string) bool {
	n := normalizeBackupCode(code)
	if len(n) != 10 {
		return false
	}
	for _, r := range n {
		if !strings.ContainsRune(backupAlphabet, r) {
			return false
		}
	}
	return true
}

func normalizeBackupCode(code string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' {
			return -1
		}
		return r
	}, strings.ToLower(strings.TrimSpace(code)))
}

func backupHash(userID int64, code string) string {
	sum := sha256.Sum256([]byte("lighthouse-backup-code:" + strconv.FormatInt(userID, 10) + ":" + normalizeBackupCode(code)))
	return hex.EncodeToString(sum[:])
}
