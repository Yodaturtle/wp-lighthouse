package keys

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRingPersistsAndSigns(t *testing.T) {
	dir := t.TempDir()
	r1, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	if r1.PublicKey() != r2.PublicKey() {
		t.Fatal("key was not persisted")
	}
	info, _ := os.Stat(filepath.Join(dir, "instance.key"))
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode is %v", info.Mode().Perm())
	}
	msg := []byte("hello")
	sig := r1.Sign(msg)
	if !Verify(r1.PublicKey(), msg, sig) {
		t.Fatal("valid signature rejected")
	}
	if Verify(r1.PublicKey(), []byte("hellO"), sig) || Verify(r1.PublicKey(), msg, "AAAA") || Verify("bad", msg, sig) {
		t.Fatal("invalid signature accepted")
	}
}

func TestEncryptDecrypt(t *testing.T) {
	r, _ := LoadOrCreate(t.TempDir())
	enc, err := r.Encrypt("s3cret")
	if err != nil {
		t.Fatal(err)
	}
	if enc == "s3cret" {
		t.Fatal("secret stored in clear text")
	}
	plain, err := r.Decrypt(enc)
	if err != nil || plain != "s3cret" {
		t.Fatalf("decrypt failed: %q %v", plain, err)
	}
	other, _ := LoadOrCreate(t.TempDir())
	if _, err := other.Decrypt(enc); err == nil {
		t.Fatal("foreign key decrypted the secret")
	}
	if p, err := r.Decrypt(""); err != nil || p != "" {
		t.Fatal("empty value must decrypt to empty")
	}
}

func TestRecoveryKey(t *testing.T) {
	priv, pub, err := NewRecoveryKey()
	if err != nil {
		t.Fatal(err)
	}
	derived, err := PublicFromSeed(priv)
	if err != nil || derived != pub {
		t.Fatal("public key derivation mismatch")
	}
	sig, err := SignWith(priv, []byte("statement"))
	if err != nil || !Verify(pub, []byte("statement"), sig) {
		t.Fatal("recovery signature invalid")
	}
	if _, err := SignWith("nonsense", []byte("x")); err == nil {
		t.Fatal("invalid seed accepted")
	}
	if !ValidPublicKey(pub) || ValidPublicKey("abc") {
		t.Fatal("public key validation wrong")
	}
}
