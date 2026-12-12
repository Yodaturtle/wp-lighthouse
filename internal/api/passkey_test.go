package api_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
	"time"

	"github.com/fxamacker/cbor/v2"

	"lighthouse/internal/auth"
)

// softKey is a passkey as a password manager would hold it: a key pair bound to one address,
// which verifies its user before every use.
type softKey struct {
	priv     *ecdsa.PrivateKey
	id       []byte
	handle   []byte
	rpID     string
	origin   string
	counter  uint32
	verified bool
}

var b64 = base64.RawURLEncoding

func newSoftKey(t *testing.T, origin string) *softKey {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 32)
	rand.Read(id)
	host := strings.TrimPrefix(strings.TrimPrefix(origin, "https://"), "http://")
	if i := strings.IndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}
	return &softKey{priv: priv, id: id, rpID: host, origin: origin, verified: true}
}

type publicKeyOptions struct {
	PublicKey struct {
		Challenge string `json:"challenge"`
		RPID      string `json:"rpId"`
		RP        struct {
			ID string `json:"id"`
		} `json:"rp"`
		User struct {
			ID string `json:"id"`
		} `json:"user"`
		UserVerification       string `json:"userVerification"`
		AuthenticatorSelection struct {
			ResidentKey      string `json:"residentKey"`
			UserVerification string `json:"userVerification"`
		} `json:"authenticatorSelection"`
		AllowCredentials []struct {
			ID string `json:"id"`
		} `json:"allowCredentials"`
	} `json:"publicKey"`
}

type ceremony struct {
	ID      string           `json:"id"`
	Options publicKeyOptions `json:"options"`
}

func (k *softKey) authData(attested bool) []byte {
	hash := sha256.Sum256([]byte(k.rpID))
	flags := byte(0x01) // user present
	if k.verified {
		flags |= 0x04
	}
	if attested {
		flags |= 0x40
	}
	k.counter++
	out := append([]byte{}, hash[:]...)
	out = append(out, flags)
	out = binary.BigEndian.AppendUint32(out, k.counter)
	if attested {
		out = append(out, make([]byte, 16)...)
		out = binary.BigEndian.AppendUint16(out, uint16(len(k.id)))
		out = append(out, k.id...)
		x, y := k.priv.X.FillBytes(make([]byte, 32)), k.priv.Y.FillBytes(make([]byte, 32))
		key, _ := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: x, -3: y})
		out = append(out, key...)
	}
	return out
}

func (k *softKey) clientData(kind, challenge string) []byte {
	raw, _ := json.Marshal(map[string]any{"type": kind, "challenge": challenge, "origin": k.origin, "crossOrigin": false})
	return raw
}

// create answers a request to create a passkey.
func (k *softKey) create(c ceremony) map[string]any {
	k.handle, _ = b64.DecodeString(c.Options.PublicKey.User.ID)
	client := k.clientData("webauthn.create", c.Options.PublicKey.Challenge)
	att, _ := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": k.authData(true)})
	return map[string]any{"id": b64.EncodeToString(k.id), "rawId": b64.EncodeToString(k.id), "type": "public-key", "authenticatorAttachment": "platform",
		"clientExtensionResults": map[string]any{},
		"response":               map[string]any{"clientDataJSON": b64.EncodeToString(client), "attestationObject": b64.EncodeToString(att), "transports": []string{"internal"}}}
}

// sign answers a request to sign in or to confirm.
func (k *softKey) sign(c ceremony) map[string]any {
	client := k.clientData("webauthn.get", c.Options.PublicKey.Challenge)
	data := k.authData(false)
	clientHash := sha256.Sum256(client)
	digest := sha256.Sum256(append(append([]byte{}, data...), clientHash[:]...))
	sig, _ := ecdsa.SignASN1(rand.Reader, k.priv, digest[:])
	return map[string]any{"id": b64.EncodeToString(k.id), "rawId": b64.EncodeToString(k.id), "type": "public-key", "clientExtensionResults": map[string]any{},
		"response": map[string]any{"clientDataJSON": b64.EncodeToString(client), "authenticatorData": b64.EncodeToString(data), "signature": b64.EncodeToString(sig), "userHandle": b64.EncodeToString(k.handle)}}
}

// staleSession replaces the session by one of the same account whose last authentication is long ago.
func (h *harness) staleSession(username string) {
	h.t.Helper()
	user, err := h.app.Store.LocalUserByName(username)
	if err != nil {
		h.t.Fatal(err)
	}
	h.useSession(h.injectSession(user.ID, auth.AdminGrants(), time.Now().Unix()-3600, nil))
}

// signedOut returns the harness with a new, signed-out browser.
func (h *harness) signedOut() *harness {
	jar, _ := cookiejar.New(nil)
	return &harness{t: h.t, app: h.app, srv: h.srv, client: &http.Client{Jar: jar}}
}

func TestPasskeySignIn(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()

	// Passkeys are bound to a domain name. An instance reached by its address only cannot offer them.
	var info struct {
		Passkeys bool `json:"passkeys"`
	}
	h.must("GET", "/api/state", nil, &info)
	if status, code := h.call("POST", "/api/account/passkeys/start", map[string]any{}, nil); info.Passkeys || status != 409 || code != "PASSKEYS_UNAVAILABLE" {
		t.Fatalf("passkeys offered for an address without a name: %v %d %s", info.Passkeys, status, code)
	}
	origin := strings.Replace(h.srv.URL, "127.0.0.1", "localhost", 1)
	h.app.Store.SetSetting("base_url", origin)
	h.must("GET", "/api/state", nil, &info)
	if !info.Passkeys {
		t.Fatal("passkeys not offered")
	}

	// Adding one: discoverable, and the device has to verify its user.
	key := newSoftKey(t, origin)
	var reg ceremony
	h.must("POST", "/api/account/passkeys/start", map[string]any{}, &reg)
	sel := reg.Options.PublicKey.AuthenticatorSelection
	if sel.ResidentKey != "required" || sel.UserVerification != "required" || reg.Options.PublicKey.RP.ID != "localhost" || reg.Options.PublicKey.User.ID == "" {
		t.Fatalf("options: %+v", reg.Options.PublicKey)
	}
	if handle, _ := b64.DecodeString(reg.Options.PublicKey.User.ID); strings.Contains(string(handle), "admin") {
		t.Fatal("the handle given to authenticators names the account")
	}
	h.must("POST", "/api/account/passkeys/finish", map[string]any{"id": reg.ID, "name": "Passwortmanager", "credential": key.create(reg)}, nil)
	// A challenge is answered once.
	if status, code := h.call("POST", "/api/account/passkeys/finish", map[string]any{"id": reg.ID, "name": "Noch einmal", "credential": key.create(reg)}, nil); status != 409 || code != "PASSKEY_EXPIRED" {
		t.Fatalf("challenge used twice: %d %s", status, code)
	}
	// A device that does not verify its user is not accepted.
	lax := newSoftKey(t, origin)
	lax.verified = false
	h.must("POST", "/api/account/passkeys/start", map[string]any{}, &reg)
	if status, _ := h.call("POST", "/api/account/passkeys/finish", map[string]any{"id": reg.ID, "credential": lax.create(reg)}, nil); status != 400 {
		t.Fatalf("passkey without user verification accepted: %d", status)
	}
	// Nor one created for another address.
	foreign := newSoftKey(t, "http://evil.example")
	h.must("POST", "/api/account/passkeys/start", map[string]any{}, &reg)
	if status, _ := h.call("POST", "/api/account/passkeys/finish", map[string]any{"id": reg.ID, "credential": foreign.create(reg)}, nil); status != 400 {
		t.Fatalf("passkey of another origin accepted: %d", status)
	}
	var sec struct {
		Passkeys []struct {
			ID         int64  `json:"id"`
			Name       string `json:"name"`
			LastUsedAt int64  `json:"last_used_at"`
		} `json:"passkeys"`
		Available bool `json:"passkeys_available"`
	}
	h.must("GET", "/api/account/security", nil, &sec)
	if len(sec.Passkeys) != 1 || sec.Passkeys[0].Name != "Passwortmanager" || !sec.Available {
		t.Fatalf("stored passkeys: %+v", sec)
	}

	// Signing in needs no name: the passkey says whose it is. No password, no code.
	secret, _, _ := auth.NewTOTPKey("Lighthouse", "admin")
	enc, _ := h.app.Keys.Encrypt(secret)
	admin, _ := h.app.Store.LocalUserByName("admin")
	h.app.Store.SetTOTPSecret(admin.ID, enc)
	h.app.Store.EnableTOTP(admin.ID, 1)
	visitor := h.signedOut()
	var login ceremony
	visitor.must("POST", "/api/login/passkey/start", map[string]any{}, &login)
	if len(login.Options.PublicKey.AllowCredentials) != 0 || login.Options.PublicKey.UserVerification != "required" || login.Options.PublicKey.RPID != "localhost" {
		t.Fatalf("sign-in options: %+v", login.Options.PublicKey)
	}
	visitor.must("POST", "/api/login/passkey/finish", map[string]any{"id": login.ID, "credential": key.sign(login)}, nil)
	var sess struct {
		User struct {
			Username string `json:"username"`
		} `json:"user"`
		Grants struct {
			Sysadmin bool `json:"sysadmin"`
		} `json:"grants"`
	}
	visitor.must("GET", "/api/session", nil, &sess)
	if sess.User.Username != "admin" || !sess.Grants.Sysadmin {
		t.Fatalf("session after passkey sign-in: %+v", sess)
	}
	h.must("GET", "/api/account/security", nil, &sec)
	if sec.Passkeys[0].LastUsedAt == 0 {
		t.Fatal("use of the passkey not recorded")
	}

	// What does not sign in: a replayed answer, a signature for another challenge, an unknown
	// passkey, a device that skipped the user verification, a blocked account.
	denied := func(name string, credential map[string]any, id string) {
		t.Helper()
		v := h.signedOut()
		if status, code := v.call("POST", "/api/login/passkey/finish", map[string]any{"id": id, "credential": credential}, nil); status < 400 {
			t.Fatalf("%s: signed in (%d %s)", name, status, code)
		}
		if status, _ := v.call("GET", "/api/session", nil, nil); status != 401 {
			t.Fatalf("%s: a session exists", name)
		}
	}
	denied("replayed answer", key.sign(login), login.ID)
	var a, b ceremony
	visitor.signedOut().must("POST", "/api/login/passkey/start", map[string]any{}, &a)
	visitor.signedOut().must("POST", "/api/login/passkey/start", map[string]any{}, &b)
	denied("answer to another challenge", key.sign(a), b.ID)
	stranger := newSoftKey(t, origin)
	stranger.handle = key.handle
	visitor.signedOut().must("POST", "/api/login/passkey/start", map[string]any{}, &a)
	denied("unknown passkey", stranger.sign(a), a.ID)
	key.verified = false
	visitor.signedOut().must("POST", "/api/login/passkey/start", map[string]any{}, &a)
	denied("no user verification", key.sign(a), a.ID)
	key.verified = true
	phish := *key
	phish.origin = "http://localhost.evil.example"
	visitor.signedOut().must("POST", "/api/login/passkey/start", map[string]any{}, &a)
	denied("signature given to another site", phish.sign(a), a.ID)
	key.counter = phish.counter

	// Confirming a sensitive action with the passkey instead of password and code.
	h.app.Store.SetSetting("stepup_required", "1")
	h.staleSession("admin")
	if status, code := h.call("POST", "/api/account/passkeys/start", map[string]any{}, nil); status != 403 || code != "STEPUP_REQUIRED" {
		t.Fatalf("passkey added without a fresh confirmation: %d %s", status, code)
	}
	var confirm ceremony
	h.must("POST", "/api/stepup/passkey/start", map[string]any{}, &confirm)
	if len(confirm.Options.PublicKey.AllowCredentials) != 1 {
		t.Fatalf("confirmation names the passkeys of the account: %+v", confirm.Options.PublicKey)
	}
	h.must("POST", "/api/stepup/passkey/finish", map[string]any{"id": confirm.ID, "credential": key.sign(confirm)}, nil)
	h.must("POST", "/api/account/passkeys/start", map[string]any{}, &reg)

	// Renaming and removing; removed means it no longer signs in.
	h.must("PATCH", "/api/account/passkeys/"+itoa(sec.Passkeys[0].ID), map[string]any{"name": "Passwortmanager"}, nil)
	h.must("GET", "/api/account/security", nil, &sec)
	if sec.Passkeys[0].Name != "Passwortmanager" {
		t.Fatalf("rename: %+v", sec.Passkeys)
	}
	h.must("DELETE", "/api/account/passkeys/"+itoa(sec.Passkeys[0].ID), nil, nil)
	visitor.signedOut().must("POST", "/api/login/passkey/start", map[string]any{}, &a)
	denied("removed passkey", key.sign(a), a.ID)

	// The way in without the identity provider stays open whatever is set: an old switch that
	// turned local sign-in off has no effect any more.
	h.must("POST", "/api/account/passkeys/start", map[string]any{}, &reg)
	h.must("POST", "/api/account/passkeys/finish", map[string]any{"id": reg.ID, "credential": key.create(reg)}, nil)
	h.app.Store.SetSetting("oidc_enabled", "1")
	h.app.Store.SetSetting("local_login", "0")
	h.must("GET", "/api/state", nil, &info)
	if !info.Passkeys {
		t.Fatal("passkeys not offered next to the central sign-in")
	}
	if status, code := visitor.signedOut().call("POST", "/api/login/passkey/start", map[string]any{}, nil); status != 200 {
		t.Fatalf("passkey sign-in next to the central sign-in: %d %s", status, code)
	}
	if status, _ := h.call("GET", "/api/session", nil, nil); status != 200 {
		t.Fatalf("local session next to the central sign-in: %d", status)
	}
}

func totpNow(t *testing.T, secret string, offset time.Duration) string {
	t.Helper()
	code, err := auth.TOTPCode(secret, time.Now().Add(offset))
	if err != nil {
		t.Fatal(err)
	}
	return code
}

// An administrator manages the local accounts: creates them, sets a password, sets up or
// removes the second factor. Backup codes stand in for the authenticator app, each once.
func TestAccountsAndBackupCodes(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	type account struct {
		ID          int64  `json:"id"`
		Username    string `json:"username"`
		Kind        string `json:"kind"`
		TOTPEnabled bool   `json:"totp_enabled"`
		Passkeys    int    `json:"passkeys"`
		BackupTotal int    `json:"backup_total"`
		BackupLeft  int    `json:"backup_left"`
	}
	find := func(name string) account {
		t.Helper()
		var list []account
		h.must("GET", "/api/users", nil, &list)
		for _, u := range list {
			if u.Username == name {
				return u
			}
		}
		t.Fatalf("account %s not listed", name)
		return account{}
	}
	signIn := func(name, password, code string) (*harness, int, string) {
		v := h.signedOut()
		status, errCode := v.call("POST", "/api/login", map[string]string{"username": name, "password": password, "code": code}, nil)
		return v, status, errCode
	}

	// Creating an account.
	for _, bad := range []map[string]string{
		{"username": "", "password": "ein-langes-passwort-1"},
		{"username": "mit leerzeichen", "password": "ein-langes-passwort-1"},
		{"username": "ADMIN", "password": "ein-langes-passwort-1"},
		{"username": "berta", "password": "kurz"},
	} {
		if status, _ := h.call("POST", "/api/users", bad, nil); status != 400 {
			t.Fatalf("account %v accepted: %d", bad, status)
		}
	}
	var created struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/users", map[string]string{"username": "berta", "display_name": "Berta Beispiel", "password": "ein-langes-passwort-1"}, &created)
	berta, status, _ := signIn("berta", "ein-langes-passwort-1", "")
	if status != 200 {
		t.Fatalf("new account cannot sign in: %d", status)
	}

	// A new password set by the administrator ends the sessions of the account.
	h.must("POST", "/api/users/"+itoa(created.ID)+"/password", map[string]string{"password": "ein-neues-passwort-2"}, nil)
	if status, _ := berta.call("GET", "/api/session", nil, nil); status != 401 {
		t.Fatalf("session survived the new password: %d", status)
	}
	if _, status, _ := signIn("berta", "ein-langes-passwort-1", ""); status != 401 {
		t.Fatal("old password still works")
	}
	if status, _ := h.call("POST", "/api/users/"+itoa(created.ID)+"/password", map[string]string{"password": "kurz"}, nil); status != 400 {
		t.Fatal("short password accepted")
	}

	// The administrator sets up the second factor for the account; it counts from the first valid code.
	var setup struct {
		Secret string `json:"secret"`
		URI    string `json:"uri"`
	}
	h.must("POST", "/api/users/"+itoa(created.ID)+"/totp/start", map[string]any{}, &setup)
	if setup.Secret == "" || !strings.Contains(setup.URI, "berta") || find("berta").TOTPEnabled {
		t.Fatalf("setup: %+v", setup)
	}
	if _, status, _ := signIn("berta", "ein-neues-passwort-2", ""); status != 200 {
		t.Fatal("a second factor that was not confirmed already locks the account")
	}
	if status, _ := h.call("POST", "/api/users/"+itoa(created.ID)+"/totp/enable", map[string]string{"code": "000000"}, nil); status != 401 {
		t.Fatalf("wrong code accepted: %d", status)
	}
	h.must("POST", "/api/users/"+itoa(created.ID)+"/totp/enable", map[string]string{"code": totpNow(t, setup.Secret, -30*time.Second)}, nil)
	if !find("berta").TOTPEnabled {
		t.Fatal("second factor not active")
	}
	if _, status, code := signIn("berta", "ein-neues-passwort-2", ""); status != 401 || code != "TOTP_REQUIRED" {
		t.Fatalf("sign-in without code: %d %s", status, code)
	}
	berta, status, _ = signIn("berta", "ein-neues-passwort-2", totpNow(t, setup.Secret, 0))
	if status != 200 {
		t.Fatalf("sign-in with code: %d", status)
	}

	// Backup codes: ten, shown once, each good for one sign-in.
	var set struct {
		Codes []string `json:"codes"`
	}
	berta.must("POST", "/api/account/backup-codes", map[string]any{}, &set)
	seen := map[string]bool{}
	for _, c := range set.Codes {
		if len(c) != 11 || c[5] != '-' || seen[c] {
			t.Fatalf("backup code %q", c)
		}
		seen[c] = true
	}
	if u := find("berta"); len(set.Codes) != 10 || u.BackupTotal != 10 || u.BackupLeft != 10 {
		t.Fatalf("backup codes: %d %+v", len(set.Codes), u)
	}
	var stored int
	for _, c := range set.Codes {
		if h.app.Store.UseBackupCode(created.ID, c) {
			stored++
		}
	}
	if stored != 0 {
		t.Fatal("backup codes are stored as they are")
	}
	if _, status, _ := signIn("berta", "ein-neues-passwort-2", strings.ToUpper(strings.ReplaceAll(set.Codes[0], "-", " "))); status != 200 {
		t.Fatalf("backup code not accepted: %d", status)
	}
	if _, status, code := signIn("berta", "ein-neues-passwort-2", set.Codes[0]); status != 401 || code != "TOTP_INVALID" {
		t.Fatalf("backup code accepted twice: %d %s", status, code)
	}
	if _, status, _ := signIn("berta", "falsch-falsch-falsch", set.Codes[1]); status != 401 || find("berta").BackupLeft != 9 {
		t.Fatalf("a wrong password consumed a backup code or signed in: %d %+v", status, find("berta"))
	}
	if _, status, _ := signIn("admin", "a-long-test-password", set.Codes[1]); status != 200 {
		// The administrator has no second factor; a code is simply not looked at.
		t.Fatalf("admin sign-in: %d", status)
	}
	if find("berta").BackupLeft != 9 {
		t.Fatal("a backup code was consumed by another account")
	}
	// A new set replaces the old one.
	var second struct {
		Codes []string `json:"codes"`
	}
	berta.must("POST", "/api/account/backup-codes", map[string]any{}, &second)
	if _, status, _ := signIn("berta", "ein-neues-passwort-2", set.Codes[2]); status != 401 {
		t.Fatal("a code of the replaced set still works")
	}
	if _, status, _ := signIn("berta", "ein-neues-passwort-2", second.Codes[0]); status != 200 {
		t.Fatal("a code of the new set does not work")
	}
	// Without a second factor there is nothing a backup code could stand in for.
	if status, _ := h.call("POST", "/api/account/backup-codes", map[string]any{}, nil); status != 400 {
		t.Fatalf("backup codes without second factor: %d", status)
	}

	// The administrator switches the second factor off: the backup codes go with it.
	h.must("POST", "/api/users/"+itoa(created.ID)+"/totp/off", map[string]any{}, nil)
	if u := find("berta"); u.TOTPEnabled || u.BackupTotal != 0 {
		t.Fatalf("after switching off: %+v", u)
	}
	if _, status, _ := signIn("berta", "ein-neues-passwort-2", ""); status != 200 {
		t.Fatal("sign-in after switching the second factor off")
	}

	// All of this needs a fresh confirmation, and none of it applies to central accounts.
	central, err := h.app.Store.UpsertOIDCUser("https://idp.example|carla", "carla", "Carla", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/password", "/totp/start", "/totp/off", "/passkeys/off"} {
		if status, _ := h.call("POST", "/api/users/"+itoa(central.ID)+path, map[string]string{"password": "ein-langes-passwort-1"}, nil); status != 400 {
			t.Fatalf("%s applied to a central account: %d", path, status)
		}
	}
	h.staleSession("admin")
	for _, path := range []string{"", "/" + itoa(created.ID) + "/password", "/" + itoa(created.ID) + "/totp/start", "/" + itoa(created.ID) + "/totp/off", "/" + itoa(created.ID) + "/passkeys/off"} {
		if status, code := h.call("POST", "/api/users"+path, map[string]string{"username": "dora", "password": "ein-langes-passwort-1"}, nil); status != 403 || code != "STEPUP_REQUIRED" {
			t.Fatalf("POST /api/users%s without a fresh confirmation: %d %s", path, status, code)
		}
	}
	// An account that is not an administrator cannot reach any of it.
	if status, _ := h.signedOut().call("POST", "/api/users", map[string]string{"username": "eva", "password": "ein-langes-passwort-1"}, nil); status != 401 {
		t.Fatalf("account created without signing in: %d", status)
	}
}
