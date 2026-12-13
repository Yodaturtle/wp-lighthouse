package objstore

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func key() []byte {
	k := make([]byte, KeySize)
	rand.Read(k)
	return k
}

func TestRoundTripSizes(t *testing.T) {
	k := key()
	for _, size := range []int{0, 1, 100, chunkSize - 1, chunkSize, chunkSize + 1, 3*chunkSize + 7, 5 << 20} {
		content := make([]byte, size)
		rand.Read(content[:size/2])
		for _, withKey := range [][]byte{nil, k} {
			enc, err := Encode(content, withKey, "x")
			if err != nil {
				t.Fatal(err)
			}
			dec, err := NewDecoder(bytes.NewReader(enc), withKey, "x")
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(dec)
			if err != nil || !bytes.Equal(got, content) {
				t.Fatalf("size %d sealed %v: %v", size, withKey != nil, err)
			}
		}
	}
}

func TestSealedRejectsChanges(t *testing.T) {
	k := key()
	content := make([]byte, 3*chunkSize+5)
	rand.Read(content)
	enc, _ := Encode(content, k, "id-a")
	read := func(data []byte, key []byte, id string) error {
		dec, err := NewDecoder(bytes.NewReader(data), key, id)
		if err != nil {
			return err
		}
		_, err = io.ReadAll(dec)
		return err
	}
	if err := read(enc, k, "id-b"); !errors.Is(err, ErrDamaged) {
		t.Fatalf("other id: %v", err)
	}
	if err := read(enc, key(), "id-a"); !errors.Is(err, ErrDamaged) {
		t.Fatalf("other key: %v", err)
	}
	if err := read(enc, nil, "id-a"); !errors.Is(err, ErrKey) {
		t.Fatalf("no key: %v", err)
	}
	flipped := append([]byte{}, enc...)
	flipped[len(flipped)/2] ^= 1
	if err := read(flipped, k, "id-a"); !errors.Is(err, ErrDamaged) {
		t.Fatalf("flipped: %v", err)
	}
	// Cut after a full sealed chunk: without the last chunk the content is not whole.
	head := headerPlain + prefixSize
	if err := read(enc[:head+chunkSize+16], k, "id-a"); !errors.Is(err, ErrDamaged) {
		t.Fatalf("cut: %v", err)
	}
	if err := read(enc[:len(enc)-1], k, "id-a"); !errors.Is(err, ErrDamaged) {
		t.Fatalf("cut one byte: %v", err)
	}
}

func TestPlainRejectsChanges(t *testing.T) {
	content := bytes.Repeat([]byte("wordpress "), 50000)
	enc, _ := Encode(content, nil, "x")
	// Every changed byte either fails or leaves the content as it was (unused bits).
	for i := headerPlain; i < len(enc); i++ {
		flipped := append([]byte{}, enc...)
		flipped[i] ^= 0x55
		dec, err := NewDecoder(bytes.NewReader(flipped), nil, "x")
		var got []byte
		if err == nil {
			got, err = io.ReadAll(dec)
		}
		if err == nil && !bytes.Equal(got, content) {
			t.Fatalf("byte %d changed the content unseen", i)
		}
	}
}

func TestStoreObjectsAndManifest(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s := Store{B: Local{Root: dir}, Prefix: "sites/abc"}
	k := key()
	content := []byte("<?php echo 'hello';")
	h := sum(content)
	if _, err := s.PutObject(ctx, h, k, bytes.NewReader(content)); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.StoredSize(ctx, h, true); !ok {
		t.Fatal("not stored")
	}
	if _, ok := s.StoredSize(ctx, h, false); ok {
		t.Fatal("stored in the wrong area")
	}
	// A content that does not fit its hash is not kept.
	if _, err := s.PutObject(ctx, sum([]byte("other")), nil, bytes.NewReader(content)); err == nil {
		t.Fatal("wrong hash accepted")
	}
	if _, ok := s.StoredSize(ctx, sum([]byte("other")), false); ok {
		t.Fatal("wrong content kept")
	}
	rc, err := s.OpenObject(ctx, h, true, k, int64(len(content)))
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(rc)
	rc.Close()
	if err != nil || !bytes.Equal(got, content) {
		t.Fatal("read back", err)
	}
	// Bounded size.
	rc, _ = s.OpenObject(ctx, h, true, k, 3)
	if _, err := io.ReadAll(rc); !errors.Is(err, ErrDamaged) {
		t.Fatal("size bound", err)
	}
	rc.Close()
	// An object swapped for another one of the same site is found out.
	other := []byte("different content")
	oh := sum(other)
	s.PutObject(ctx, oh, k, bytes.NewReader(other))
	data, _ := os.ReadFile(filepath.Join(dir, s.ObjectName(oh, true)))
	os.WriteFile(filepath.Join(dir, s.ObjectName(h, true)), data, 0o640)
	rc, _ = s.OpenObject(ctx, h, true, k, 0)
	if _, err := io.ReadAll(rc); !errors.Is(err, ErrDamaged) {
		t.Fatal("swap not seen", err)
	}
	rc.Close()

	var buf bytes.Buffer
	mw, _ := NewManifestWriter(&buf, Header{Name: "Shop", Created: 5, DB: true, Files: true})
	mw.Add(Entry{Kind: "s", Name: "wp_posts", Hash: h, Size: 3})
	mw.Add(Entry{Kind: "f", Name: "wp-config.php", Hash: oh, Size: 18, Time: 7, Mode: 0o644})
	mw.Flush()
	if _, err := s.PutManifest(ctx, "abc123", k, &buf); err != nil {
		t.Fatal(err)
	}
	mr, err := s.OpenManifest(ctx, "abc123", k)
	if err != nil {
		t.Fatal(err)
	}
	var entries []Entry
	if err := mr.Each(func(e Entry) error { entries = append(entries, e); return nil }); err != nil {
		t.Fatal(err)
	}
	mr.Close()
	if mr.Header.Name != "Shop" || len(entries) != 2 || entries[1].Mode != 0o644 || entries[0].Name != "wp_posts" {
		t.Fatalf("%+v %+v", mr.Header, entries)
	}
	if _, err := s.OpenManifest(ctx, "../x", k); err == nil {
		t.Fatal("bad folder accepted")
	}
	var hashes []string
	s.ListObjects(ctx, true, func(hash string, _ int64) error { hashes = append(hashes, hash); return nil })
	if len(hashes) != 2 {
		t.Fatal(hashes)
	}
}

func TestCleanName(t *testing.T) {
	for _, bad := range []string{"", "/a", "a/../b", "a//b", "a\\b", "c:x", ".tmp-1", "a/./b"} {
		if CleanName(bad) {
			t.Fatal(bad)
		}
	}
	if !CleanName("sites/x/objects/plain/ab/cd/" + strings.Repeat("a", 64)) {
		t.Fatal("good name refused")
	}
}
