package app

import (
	"io"
	"log/slog"
	"testing"

	"lighthouse/internal/config"
	"lighthouse/internal/keys"
	"lighthouse/internal/store"
)

// The emergency switch for the second factor also removes the passkeys, so the password signs in again.
func TestResetTOTPRemovesPasskeys(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	id, err := st.CreateLocalUser("admin", "Admin", "x")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddPasskey(store.Passkey{UserID: id, CredentialID: "c1", Name: "Gerät", Credential: "{}"}); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{DataDir: dir, KeyDir: dir + "/keys", AllowInsecure: true, ResetTOTP: true}
	ring, err := keys.LoadOrCreate(cfg.KeyDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(cfg, st, ring, slog.New(slog.NewTextHandler(io.Discard, nil)), "test"); err != nil {
		t.Fatal(err)
	}
	if list, _ := st.Passkeys(id); len(list) != 0 {
		t.Fatalf("passkeys left: %d", len(list))
	}
}
