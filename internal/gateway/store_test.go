package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func storeSetup(t *testing.T) (string, Store, *Handler) {
	t.Helper()
	h, c, _ := setup(t, nil)
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	h.Store = root
	return dir, Store{C: c}, h
}

func TestStoreRoundTrip(t *testing.T) {
	dir, s, _ := storeSetup(t)
	ctx := context.Background()
	if err := s.Test(ctx, "lh"); err != nil {
		t.Fatal("test:", err)
	}
	// Larger than one part, and exactly one part.
	for _, size := range []int{StorePart*2 + 12345, StorePart, 0, 7} {
		data := make([]byte, size)
		rand.Read(data)
		name := "lh/objects/plain/ab/file" + string(rune('a'+size%26))
		n, err := s.Put(ctx, name, bytes.NewReader(data))
		if err != nil || n != int64(size) {
			t.Fatalf("put %d: %d %v", size, n, err)
		}
		if got, err := s.Size(ctx, name); err != nil || got != int64(size) {
			t.Fatalf("size %d: %d %v", size, got, err)
		}
		rc, err := s.Open(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		back, err := io.ReadAll(rc)
		if err != nil || !bytes.Equal(back, data) {
			t.Fatalf("read back %d: %v", size, err)
		}
	}
	var names []string
	if err := s.List(ctx, "lh", func(name string, _ int64) error { names = append(names, name); return nil }); err != nil || len(names) != 4 {
		t.Fatalf("list: %v %v", names, err)
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, storeUploads)); len(entries) != 0 {
		t.Fatal("uploads left:", len(entries))
	}
	if _, err := s.Open(ctx, "lh/missing"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("missing:", err)
	}
	if err := s.Remove(ctx, "lh/missing"); err != nil {
		t.Fatal("remove missing:", err)
	}
	if err := s.List(ctx, "nothing", func(string, int64) error { return nil }); err != nil {
		t.Fatal("list missing folder:", err)
	}
	if err := s.RemoveAll(ctx, "lh"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "lh")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("folder left")
	}
}

func TestStoreRefuses(t *testing.T) {
	dir, s, h := storeSetup(t)
	ctx := context.Background()
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "secret"), []byte("secret"), 0o600)
	os.Symlink(outside, filepath.Join(dir, "link"))
	for _, name := range []string{"../x", "/etc/passwd", "a/../../x", "a//b", "./a", storeUploads + "/x", "link/secret", "a\\b"} {
		if _, err := s.Put(ctx, name, strings.NewReader("x")); err == nil {
			t.Errorf("put %q accepted", name)
		}
		if rc, err := s.Open(ctx, name); err == nil {
			data, _ := io.ReadAll(rc)
			t.Errorf("read %q: %q", name, data)
		}
	}
	if err := s.RemoveAll(ctx, ""); err == nil {
		t.Error("remove everything accepted")
	}
	// A part with a wrong checksum leaves nothing behind.
	raw, _ := json.Marshal(StoreRequest{Op: "put", Name: "a", Upload: strings.Repeat("ab", 16), Data: []byte("data"), Final: true, Size: 4, SHA256: strings.Repeat("0", 64)})
	if a := h.serveStore(raw); a.Error != StoreInvalid {
		t.Fatal("wrong checksum:", a)
	}
	if _, err := os.Stat(filepath.Join(dir, "a")); err == nil {
		t.Fatal("file with a wrong checksum")
	}
	// A gap in the parts is refused.
	raw, _ = json.Marshal(StoreRequest{Op: "put", Name: "b", Upload: strings.Repeat("cd", 16), Offset: 10, Data: []byte("x")})
	if a := h.serveStore(raw); a.Error != StoreInvalid {
		t.Fatal("gap:", a)
	}
	// Without a folder the gateway keeps nothing.
	h.Store = nil
	if _, err := s.Put(ctx, "a", strings.NewReader("x")); !errors.Is(err, ErrStoreDisabled) {
		t.Fatal("disabled:", err)
	}
	// Another token is refused.
	s.C.Token = "anderes-token-mit-genug-laenge-xx"
	if _, err := s.Size(ctx, "a"); err == nil {
		t.Fatal("other token accepted")
	}
}
