package gateway

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
)

// A gateway can keep files for Lighthouse in a folder of its own (LIGHTHOUSE_GATEWAY_STORAGE),
// for instance a share of a NAS mounted into the container. Lighthouse sends every operation as
// a signed envelope to /store, as it does for /relay; the answers are signed as well. Files go
// in parts: a part is written to a temporary file and the file takes its name only when the last
// part arrived and size and checksum match.

// Limits of the store.
const (
	StorePart       = 8 << 20 // data in one envelope; with Base64 about 11 MB per request
	StoreListMax    = 5000    // names in one answer of a listing
	storeUploads    = ".lighthouse-uploads"
	storeUploadsAge = 24 * time.Hour
)

// Error kinds of the store.
const (
	StoreMissing  = "missing"  // the file is not there
	StoreDisabled = "disabled" // the gateway keeps no files
	StoreInvalid  = "invalid"  // the request is not acceptable
	StoreIO       = "io"       // the folder could not be read or written
)

// StoreRequest is one operation on the files of the gateway.
type StoreRequest struct {
	Op     string `json:"op"` // put, get, size, remove, list, remove_all
	Name   string `json:"name,omitempty"`
	Upload string `json:"upload,omitempty"` // put: the upload the part belongs to
	Offset int64  `json:"offset,omitempty"`
	Data   []byte `json:"data,omitempty"`
	Final  bool   `json:"final,omitempty"`  // put: the last part
	Size   int64  `json:"size,omitempty"`   // put, last part: size of the whole file
	SHA256 string `json:"sha256,omitempty"` // put, last part: checksum of the whole file
	Length int64  `json:"length,omitempty"` // get: how much to read
	After  string `json:"after,omitempty"`  // list: names after this one
}

// StoreEntry is a file in a listing.
type StoreEntry struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// StoreAnswer is the result of a store operation.
type StoreAnswer struct {
	Error   string       `json:"error,omitempty"`
	Detail  string       `json:"detail,omitempty"`
	Size    int64        `json:"size,omitempty"`
	Data    []byte       `json:"data,omitempty"`
	EOF     bool         `json:"eof,omitempty"`
	Entries []StoreEntry `json:"entries,omitempty"`
	More    bool         `json:"more,omitempty"`
	Version string       `json:"version,omitempty"`
}

var uploadID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// storeName reports whether a name may be used in the store: relative, without "." or ".."
// segments and outside the folder of the uploads.
func storeName(name string) bool {
	if name == "" || len(name) > 1024 || strings.ContainsAny(name, "\\\x00") || strings.HasPrefix(name, "/") || path.Clean(name) != name {
		return false
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == "" || seg == "." || seg == ".." || seg == storeUploads {
			return false
		}
	}
	return true
}

func storeFail(kind string, err error) StoreAnswer {
	if errors.Is(err, fs.ErrNotExist) {
		return StoreAnswer{Error: StoreMissing}
	}
	a := StoreAnswer{Error: kind}
	if err != nil {
		a.Detail = trim(err.Error(), 200)
	}
	return a
}

// serveStore carries out a store operation in the folder of the gateway.
func (h *Handler) serveStore(raw []byte) StoreAnswer {
	if h.Store == nil {
		return StoreAnswer{Error: StoreDisabled}
	}
	var req StoreRequest
	if json.Unmarshal(raw, &req) != nil {
		return StoreAnswer{Error: StoreInvalid, Detail: "bad envelope"}
	}
	folderOp := req.Op == "list" || req.Op == "remove_all"
	if !storeName(req.Name) && !(folderOp && req.Name == "") {
		return StoreAnswer{Error: StoreInvalid, Detail: "name"}
	}
	root := h.Store
	switch req.Op {
	case "put":
		return h.storePut(req)
	case "get":
		f, err := root.Open(req.Name)
		if err != nil {
			return storeFail(StoreIO, err)
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			return storeFail(StoreIO, fs.ErrNotExist)
		}
		if req.Offset < 0 || req.Offset > info.Size() {
			return StoreAnswer{Error: StoreInvalid, Detail: "offset"}
		}
		// At most one part is read, and never more than the file holds after the offset.
		n := req.Length
		if n < 1 {
			n = 1
		}
		if n > StorePart {
			n = StorePart
		}
		if left := info.Size() - req.Offset; n > left {
			n = left
		}
		// The buffer grows with what is read; its size never comes from the request.
		data, err := io.ReadAll(io.NewSectionReader(f, req.Offset, n))
		if err != nil {
			return storeFail(StoreIO, err)
		}
		return StoreAnswer{Data: data, Size: info.Size(), EOF: req.Offset+int64(len(data)) >= info.Size()}
	case "size":
		info, err := root.Stat(req.Name)
		if err != nil || !info.Mode().IsRegular() {
			return storeFail(StoreIO, fs.ErrNotExist)
		}
		return StoreAnswer{Size: info.Size()}
	case "remove":
		if err := root.Remove(req.Name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return storeFail(StoreIO, err)
		}
		return StoreAnswer{}
	case "remove_all":
		if req.Name == "" {
			return StoreAnswer{Error: StoreInvalid, Detail: "name"}
		}
		if err := root.RemoveAll(req.Name); err != nil {
			return storeFail(StoreIO, err)
		}
		return StoreAnswer{}
	case "list":
		return h.storeList(req)
	}
	return StoreAnswer{Error: StoreInvalid, Detail: "op"}
}

func (h *Handler) storePut(req StoreRequest) StoreAnswer {
	root := h.Store
	if !uploadID.MatchString(req.Upload) || len(req.Data) > StorePart || req.Offset < 0 {
		return StoreAnswer{Error: StoreInvalid, Detail: "upload"}
	}
	if err := root.MkdirAll(storeUploads, 0o700); err != nil {
		return storeFail(StoreIO, err)
	}
	tmp := storeUploads + "/" + req.Upload
	flag := os.O_RDWR | os.O_CREATE
	if req.Offset == 0 {
		flag |= os.O_TRUNC
		h.sweepUploads()
	}
	f, err := root.OpenFile(tmp, flag, 0o600)
	if err != nil {
		return storeFail(StoreIO, err)
	}
	info, err := f.Stat()
	if err != nil || info.Size() != req.Offset {
		f.Close()
		return StoreAnswer{Error: StoreInvalid, Detail: "offset"}
	}
	if _, err := f.WriteAt(req.Data, req.Offset); err != nil {
		f.Close()
		root.Remove(tmp)
		return storeFail(StoreIO, err)
	}
	if !req.Final {
		if err := f.Close(); err != nil {
			return storeFail(StoreIO, err)
		}
		return StoreAnswer{Size: req.Offset + int64(len(req.Data))}
	}
	// The last part: the file takes its name only when it is complete and unchanged.
	fail := func(a StoreAnswer) StoreAnswer {
		f.Close()
		root.Remove(tmp)
		return a
	}
	if err := f.Sync(); err != nil {
		return fail(storeFail(StoreIO, err))
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return fail(storeFail(StoreIO, err))
	}
	sum := sha256.New()
	n, err := io.Copy(sum, f)
	if err != nil {
		return fail(storeFail(StoreIO, err))
	}
	if n != req.Size || hex.EncodeToString(sum.Sum(nil)) != req.SHA256 {
		return fail(StoreAnswer{Error: StoreInvalid, Detail: "checksum"})
	}
	if err := f.Close(); err != nil {
		root.Remove(tmp)
		return storeFail(StoreIO, err)
	}
	if dir := path.Dir(req.Name); dir != "." {
		if err := root.MkdirAll(dir, 0o750); err != nil {
			root.Remove(tmp)
			return storeFail(StoreIO, err)
		}
	}
	if err := root.Rename(tmp, req.Name); err != nil {
		root.Remove(tmp)
		return storeFail(StoreIO, err)
	}
	return StoreAnswer{Size: n}
}

// sweepUploads removes uploads that were left unfinished.
func (h *Handler) sweepUploads() {
	entries, err := fs.ReadDir(h.Store.FS(), storeUploads)
	if err != nil {
		return
	}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && h.now().Sub(info.ModTime()) > storeUploadsAge {
			h.Store.Remove(storeUploads + "/" + e.Name())
		}
	}
}

func (h *Handler) storeList(req StoreRequest) StoreAnswer {
	dir := req.Name
	if dir == "" {
		dir = "."
	}
	var out StoreAnswer
	var names []StoreEntry
	err := fs.WalkDir(h.Store.FS(), dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == dir && errors.Is(err, fs.ErrNotExist) {
				return fs.SkipAll
			}
			return err
		}
		if d.IsDir() {
			if d.Name() == storeUploads {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || p <= req.After {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		names = append(names, StoreEntry{Name: p, Size: info.Size()})
		return nil
	})
	if err != nil {
		return storeFail(StoreIO, err)
	}
	sort.Slice(names, func(i, j int) bool { return names[i].Name < names[j].Name })
	if len(names) > StoreListMax {
		names, out.More = names[:StoreListMax], true
	}
	out.Entries = names
	return out
}

// ---- Lighthouse side ----

// Store keeps files on a gateway; it serves as a backend of the object store of Lighthouse.
// Folder, when set, is the folder on the gateway all names lie below.
type Store struct {
	C      *Client
	Folder string
}

func (s Store) full(name string) string {
	if s.Folder == "" {
		return name
	}
	if name == "" {
		return s.Folder
	}
	return s.Folder + "/" + name
}

// ErrStoreDisabled: the gateway keeps no files, or is too old for it.
var ErrStoreDisabled = errors.New("gateway keeps no files")

func (s Store) do(ctx context.Context, req StoreRequest) (StoreAnswer, error) {
	var out StoreAnswer
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	raw, err := json.Marshal(req)
	if err != nil {
		return out, err
	}
	answer, status, err := s.C.callRaw(ctx, "/store", raw)
	if status == 404 {
		return out, ErrStoreDisabled
	}
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(answer, &out); err != nil {
		return out, &Error{s.C.Name, "answer unreadable", err}
	}
	switch out.Error {
	case "":
		return out, nil
	case StoreMissing:
		return out, fs.ErrNotExist
	case StoreDisabled:
		return out, ErrStoreDisabled
	}
	return out, fmt.Errorf("gateway %s: %s %s", s.C.Name, out.Error, out.Detail)
}

// Put stores a file in parts; it takes its name only when complete.
func (s Store) Put(ctx context.Context, name string, r io.Reader) (int64, error) {
	upload := newNonce()
	br := bufio.NewReaderSize(r, 64<<10)
	sum := sha256.New()
	buf := make([]byte, StorePart)
	var offset int64
	for {
		n, err := io.ReadFull(br, buf)
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return 0, err
		}
		final := n < len(buf)
		if !final {
			if _, perr := br.Peek(1); errors.Is(perr, io.EOF) {
				final = true
			}
		}
		sum.Write(buf[:n])
		req := StoreRequest{Op: "put", Name: s.full(name), Upload: upload, Offset: offset, Data: buf[:n], Final: final}
		if final {
			req.Size, req.SHA256 = offset+int64(n), hex.EncodeToString(sum.Sum(nil))
		}
		if _, err := s.do(ctx, req); err != nil {
			return 0, err
		}
		offset += int64(n)
		if final {
			return offset, nil
		}
	}
}

// Open reads a file in parts.
func (s Store) Open(ctx context.Context, name string) (io.ReadCloser, error) {
	first, err := s.do(ctx, StoreRequest{Op: "get", Name: s.full(name), Length: StorePart})
	if err != nil {
		return nil, err
	}
	return &storeReader{s: s, ctx: ctx, name: name, buf: first.Data, offset: int64(len(first.Data)), eof: first.EOF}, nil
}

type storeReader struct {
	s      Store
	ctx    context.Context
	name   string
	buf    []byte
	offset int64
	eof    bool
}

func (r *storeReader) Read(p []byte) (int, error) {
	for len(r.buf) == 0 {
		if r.eof {
			return 0, io.EOF
		}
		next, err := r.s.do(r.ctx, StoreRequest{Op: "get", Name: r.s.full(r.name), Offset: r.offset, Length: StorePart})
		if err != nil {
			return 0, err
		}
		if len(next.Data) == 0 && !next.EOF {
			return 0, io.ErrUnexpectedEOF
		}
		r.buf, r.offset, r.eof = next.Data, r.offset+int64(len(next.Data)), next.EOF
	}
	n := copy(p, r.buf)
	r.buf = r.buf[n:]
	return n, nil
}

func (r *storeReader) Close() error { return nil }

// Size tells the size of a file.
func (s Store) Size(ctx context.Context, name string) (int64, error) {
	out, err := s.do(ctx, StoreRequest{Op: "size", Name: s.full(name)})
	return out.Size, err
}

// Remove deletes a file; a missing one is no error.
func (s Store) Remove(ctx context.Context, name string) error {
	_, err := s.do(ctx, StoreRequest{Op: "remove", Name: s.full(name)})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// RemoveAll deletes a folder with everything in it.
func (s Store) RemoveAll(ctx context.Context, dir string) error {
	_, err := s.do(ctx, StoreRequest{Op: "remove_all", Name: s.full(dir)})
	return err
}

// List calls fn for every file below a folder.
func (s Store) List(ctx context.Context, dir string, fn func(name string, size int64) error) error {
	after := ""
	for {
		out, err := s.do(ctx, StoreRequest{Op: "list", Name: s.full(dir), After: after})
		if err != nil {
			return err
		}
		for _, e := range out.Entries {
			after = e.Name
			name, ok := strings.CutPrefix(e.Name, s.full("")+"/")
			if s.Folder == "" {
				name, ok = e.Name, true
			}
			if !ok {
				continue
			}
			if err := fn(name, e.Size); err != nil {
				return err
			}
		}
		if !out.More {
			return nil
		}
	}
}

// Test writes, reads back and removes a small file below a folder.
func (s Store) Test(ctx context.Context, dir string) error {
	name := dir + "/.lighthouse-test-" + newNonce()[:12]
	want := "lighthouse " + name
	if _, err := s.Put(ctx, name, strings.NewReader(want)); err != nil {
		return err
	}
	defer s.Remove(context.WithoutCancel(ctx), name)
	rc, err := s.Open(ctx, name)
	if err != nil {
		return err
	}
	got, err := io.ReadAll(io.LimitReader(rc, 1<<10))
	rc.Close()
	if err != nil {
		return err
	}
	if string(got) != want {
		return errors.New("gateway store: read back something else")
	}
	return nil
}
