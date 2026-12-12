// Package keys manages the cryptographic material of a Lighthouse instance.
//
// Two files live in the key directory, deliberately outside the database:
//
//	instance.key  Ed25519 seed. Signs commands sent to sites and package manifests.
//	app.key       32 random bytes. Encrypts secrets stored in the database (AES-256-GCM).
//	installed     Written by the first-run setup: the public half of the recovery key.
//	              While it exists, a new setup needs the matching recovery key.
//
// The recovery key is generated here but never persisted: only its public half
// is stored by the caller. Whoever holds the private half can move sites to a
// new instance key, so it must stay offline.
package keys

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Ring holds the loaded key material.
type Ring struct {
	mu       sync.RWMutex
	dir      string
	instance ed25519.PrivateKey
	appKey   []byte
}

// LoadOrCreate reads the key files from dir and creates missing ones.
func LoadOrCreate(dir string) (*Ring, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create key directory: %w", err)
	}
	seed, err := loadOrCreateFile(filepath.Join(dir, "instance.key"), ed25519.SeedSize)
	if err != nil {
		return nil, err
	}
	appKey, err := loadOrCreateFile(filepath.Join(dir, "app.key"), 32)
	if err != nil {
		return nil, err
	}
	return &Ring{dir: dir, instance: ed25519.NewKeyFromSeed(seed), appKey: appKey}, nil
}

func loadOrCreateFile(path string, size int) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err == nil {
		key, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
		if decErr != nil || len(key) != size {
			return nil, fmt.Errorf("key file %s is invalid", filepath.Base(path))
		}
		return key, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read key file %s: %w", filepath.Base(path), err)
	}
	key := make([]byte, size)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	enc := base64.StdEncoding.EncodeToString(key) + "\n"
	if err := os.WriteFile(path, []byte(enc), 0o600); err != nil {
		return nil, fmt.Errorf("write key file %s: %w", filepath.Base(path), err)
	}
	return key, nil
}

// PublicKey returns the base64 encoded instance public key.
func (r *Ring) PublicKey() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return base64.StdEncoding.EncodeToString(r.instance.Public().(ed25519.PublicKey))
}

// Rotate replaces the instance key with a fresh one. Sites keep trusting the old
// key until they are moved over with a statement signed by the recovery key.
func (r *Ring) Rotate() error {
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return err
	}
	path := filepath.Join(r.dir, "instance.key")
	tmp := path + ".new"
	if err := os.WriteFile(tmp, []byte(base64.StdEncoding.EncodeToString(seed)+"\n"), 0o600); err != nil {
		return fmt.Errorf("write key file: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("replace key file: %w", err)
	}
	r.mu.Lock()
	r.instance = ed25519.NewKeyFromSeed(seed)
	r.mu.Unlock()
	return nil
}

// Sign signs msg with the instance key and returns a base64 signature.
func (r *Ring) Sign(msg []byte) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return base64.StdEncoding.EncodeToString(ed25519.Sign(r.instance, msg))
}

// Verify checks a base64 signature against a base64 Ed25519 public key.
func Verify(pubKeyB64 string, msg []byte, sigB64 string) bool {
	pub, err := base64.StdEncoding.DecodeString(pubKeyB64)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return false
	}
	sig, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(ed25519.PublicKey(pub), msg, sig)
}

// ValidPublicKey reports whether s is a base64 encoded Ed25519 public key.
func ValidPublicKey(s string) bool {
	pub, err := base64.StdEncoding.DecodeString(s)
	return err == nil && len(pub) == ed25519.PublicKeySize
}

// SignWith signs msg with a base64 encoded Ed25519 seed (used for the recovery key).
func SignWith(seedB64 string, msg []byte) (string, error) {
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(seedB64))
	if err != nil || len(seed) != ed25519.SeedSize {
		return "", errors.New("invalid key")
	}
	return base64.StdEncoding.EncodeToString(ed25519.Sign(ed25519.NewKeyFromSeed(seed), msg)), nil
}

// PublicFromSeed derives the base64 public key from a base64 seed.
func PublicFromSeed(seedB64 string) (string, error) {
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(seedB64))
	if err != nil || len(seed) != ed25519.SeedSize {
		return "", errors.New("invalid key")
	}
	pub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	return base64.StdEncoding.EncodeToString(pub), nil
}

// NewRecoveryKey creates a fresh key pair and returns (private seed, public key), both base64.
func NewRecoveryKey() (string, string, error) {
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return "", "", err
	}
	pub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	return base64.StdEncoding.EncodeToString(seed), base64.StdEncoding.EncodeToString(pub), nil
}

// Fingerprint returns a short human comparable fingerprint over the given base64 public keys.
func Fingerprint(pubKeys ...string) string {
	h := sha256.New()
	for _, k := range pubKeys {
		h.Write([]byte(k))
		h.Write([]byte{0})
	}
	s := strings.ToUpper(hex.EncodeToString(h.Sum(nil))[:16])
	return s[0:4] + "-" + s[4:8] + "-" + s[8:12] + "-" + s[12:16]
}

// Encrypt seals a secret for storage in the database.
func (r *Ring) Encrypt(plain string) (string, error) {
	block, err := aes.NewCipher(r.appKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return "v1:" + base64.StdEncoding.EncodeToString(gcm.Seal(nonce, nonce, []byte(plain), nil)), nil
}

// Decrypt opens a value produced by Encrypt. An empty input yields an empty secret.
func (r *Ring) Decrypt(enc string) (string, error) {
	if enc == "" {
		return "", nil
	}
	if !strings.HasPrefix(enc, "v1:") {
		return "", errors.New("unknown secret format")
	}
	raw, err := base64.StdEncoding.DecodeString(enc[3:])
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(r.appKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("secret too short")
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], nil)
	if err != nil {
		return "", errors.New("secret cannot be decrypted")
	}
	return string(plain), nil
}

// RandomToken returns n random bytes as URL safe base64 without padding.
func RandomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // the system random source is unavailable; nothing sensible can continue
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// HashToken returns the hex SHA-256 of a token for storage and lookup.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// installedFile marks the key directory as belonging to a set up installation.
const installedFile = "installed"

type installedMark struct {
	RecoveryPublic string `json:"recovery_public"`
	At             int64  `json:"at"`
}

// Installed returns the public recovery key recorded by the setup of this installation.
// A marker that cannot be read counts as present, with an empty key, so no setup can
// pass on a read error.
func (r *Ring) Installed() (recoveryPublic string, present bool) {
	raw, err := os.ReadFile(filepath.Join(r.dir, installedFile))
	if errors.Is(err, os.ErrNotExist) {
		return "", false
	}
	if err != nil {
		return "", true
	}
	var m installedMark
	if json.Unmarshal(raw, &m) != nil {
		return "", true
	}
	return m.RecoveryPublic, true
}

// MarkInstalled records the public recovery key in the key directory. The file is written
// to a temporary name first, so it is either complete or absent.
func (r *Ring) MarkInstalled(recoveryPublic string, at int64) error {
	body, err := json.Marshal(installedMark{RecoveryPublic: recoveryPublic, At: at})
	if err != nil {
		return err
	}
	path := filepath.Join(r.dir, installedFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(body, '\n'), 0o600); err != nil {
		return fmt.Errorf("write %s: %w", installedFile, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("write %s: %w", installedFile, err)
	}
	return nil
}
