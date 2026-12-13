package objstore

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"regexp"
	"strings"
)

var hexHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ValidHash tells whether a text is a SHA-256 in lowercase hexadecimal digits.
func ValidHash(h string) bool { return hexHash.MatchString(h) }

var folderName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Store is the part of a backend that holds the backups of one site: its objects and the
// manifests of its points. Objects of sealed and of plain points lie apart, so switching the
// encryption of a site never mixes the two.
type Store struct {
	B      Backend
	Prefix string
}

func area(sealed bool) string {
	if sealed {
		return "sealed"
	}
	return "plain"
}

// ObjectName is where the object with a hash lies.
func (s Store) ObjectName(hash string, sealed bool) string {
	return s.Prefix + "/objects/" + area(sealed) + "/" + hash[:2] + "/" + hash[2:4] + "/" + hash
}

func (s Store) manifestName(folder string) string { return s.Prefix + "/points/" + folder + ".lhm" }

// PutObject stores a content under its hash, sealed with the key when one is given. The content
// is checked against the hash while it is written; a wrong one is not kept.
func (s Store) PutObject(ctx context.Context, hash string, key []byte, content io.Reader) (int64, error) {
	if !ValidHash(hash) {
		return 0, ErrName
	}
	check, err := NewHashReader(content, hash, 0)
	if err != nil {
		return 0, err
	}
	pr, pw := io.Pipe()
	go func() {
		enc, err := NewEncoder(pw, key, hash)
		if err == nil {
			_, err = io.Copy(enc, check)
			if cerr := enc.Close(); err == nil {
				err = cerr
			}
		}
		pw.CloseWithError(err)
	}()
	n, err := s.B.Put(ctx, s.ObjectName(hash, key != nil), pr)
	pr.CloseWithError(err)
	return n, err
}

// StoredSize tells whether an object is there and how much room it takes.
func (s Store) StoredSize(ctx context.Context, hash string, sealed bool) (int64, bool) {
	if !ValidHash(hash) {
		return 0, false
	}
	n, err := s.B.Size(ctx, s.ObjectName(hash, sealed))
	return n, err == nil
}

// OpenObject reads the content of an object. The reader fails at its end when the content is
// not the one of the hash or is longer than the size given (0: no bound).
func (s Store) OpenObject(ctx context.Context, hash string, sealed bool, key []byte, size int64) (io.ReadCloser, error) {
	if !ValidHash(hash) {
		return nil, ErrName
	}
	if sealed && key == nil {
		return nil, ErrKey
	}
	if !sealed {
		key = nil
	}
	f, err := s.B.Open(ctx, s.ObjectName(hash, sealed))
	if err != nil {
		return nil, err
	}
	dec, err := NewDecoder(f, key, hash)
	if err != nil {
		f.Close()
		return nil, err
	}
	check, err := NewHashReader(dec, hash, size)
	if err != nil {
		dec.Close()
		f.Close()
		return nil, err
	}
	return &readCloser{Reader: check, closers: []io.Closer{dec, f}}, nil
}

// RemoveObject deletes an object.
func (s Store) RemoveObject(ctx context.Context, hash string, sealed bool) error {
	if !ValidHash(hash) {
		return ErrName
	}
	return s.B.Remove(ctx, s.ObjectName(hash, sealed))
}

// ListObjects calls fn for every object of one area with its hash and the room it takes.
func (s Store) ListObjects(ctx context.Context, sealed bool, fn func(hash string, stored int64) error) error {
	return s.B.List(ctx, s.Prefix+"/objects/"+area(sealed), func(name string, size int64) error {
		hash := name[strings.LastIndex(name, "/")+1:]
		if !ValidHash(hash) {
			return nil
		}
		return fn(hash, size)
	})
}

// PutManifest stores the manifest of a point, sealed with the key when one is given.
func (s Store) PutManifest(ctx context.Context, folder string, key []byte, m io.Reader) (int64, error) {
	if !folderName.MatchString(folder) {
		return 0, ErrName
	}
	pr, pw := io.Pipe()
	go func() {
		enc, err := NewEncoder(pw, key, "manifest/"+folder)
		if err == nil {
			_, err = io.Copy(enc, m)
			if cerr := enc.Close(); err == nil {
				err = cerr
			}
		}
		pw.CloseWithError(err)
	}()
	n, err := s.B.Put(ctx, s.manifestName(folder), pr)
	pr.CloseWithError(err)
	return n, err
}

// OpenManifest reads the manifest of a point.
func (s Store) OpenManifest(ctx context.Context, folder string, key []byte) (*ManifestReader, error) {
	if !folderName.MatchString(folder) {
		return nil, ErrName
	}
	f, err := s.B.Open(ctx, s.manifestName(folder))
	if err != nil {
		return nil, err
	}
	dec, err := NewDecoder(f, key, "manifest/"+folder)
	if err != nil {
		f.Close()
		return nil, err
	}
	mr, err := newManifestReader(&readCloser{Reader: dec, closers: []io.Closer{dec, f}})
	if err != nil {
		dec.Close()
		f.Close()
		return nil, err
	}
	return mr, nil
}

// HasManifest tells whether the manifest of a point is there.
func (s Store) HasManifest(ctx context.Context, folder string) bool {
	if !folderName.MatchString(folder) {
		return false
	}
	_, err := s.B.Size(ctx, s.manifestName(folder))
	return err == nil
}

// RemoveManifest deletes the manifest of a point.
func (s Store) RemoveManifest(ctx context.Context, folder string) error {
	if !folderName.MatchString(folder) {
		return ErrName
	}
	return s.B.Remove(ctx, s.manifestName(folder))
}

// Missing tells whether an error says that a file is not there.
func Missing(err error) bool { return errors.Is(err, fs.ErrNotExist) }

type readCloser struct {
	io.Reader
	closers []io.Closer
}

func (r *readCloser) Close() error {
	var first error
	for _, c := range r.closers {
		if err := c.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// Header is the first line of a manifest: what the point is of.
type Header struct {
	Version int    `json:"v"`
	Name    string `json:"name"`
	URL     string `json:"url"`
	Created int64  `json:"created"`
	DB      bool   `json:"db"`
	Files   bool   `json:"files"`
	Tables  int    `json:"tables"`
	Rows    int64  `json:"rows"`
	Views   int    `json:"views"`
	LeftOut int    `json:"left_out"`
	// Facts of the site for restoring by hand.
	Home    string   `json:"home"`
	SiteURL string   `json:"siteurl"`
	Prefix  string   `json:"prefix"`
	WP      string   `json:"wp"`
	PHP     string   `json:"php"`
	DBInfo  string   `json:"dbinfo"`
	Charset string   `json:"charset"`
	Collate string   `json:"collate"`
	Root    string   `json:"root"`
	Tech    []string `json:"tech,omitempty"`
}

// Entry is one line after the header: a piece of the SQL dump in its order ("s"), or a file ("f").
type Entry struct {
	Kind string `json:"k"`
	Name string `json:"n"`
	Hash string `json:"h"`
	Size int64  `json:"z"`
	Time int64  `json:"t,omitempty"`
	Mode uint32 `json:"m,omitempty"`
	// Check is what the site said about a table, to tell next time whether it changed.
	Check string `json:"c,omitempty"`
}

// ManifestWriter writes a manifest line by line.
type ManifestWriter struct {
	w   *bufio.Writer
	enc *json.Encoder
}

// NewManifestWriter starts a manifest with its header.
func NewManifestWriter(w io.Writer, h Header) (*ManifestWriter, error) {
	bw := bufio.NewWriterSize(w, 64<<10)
	mw := &ManifestWriter{w: bw, enc: json.NewEncoder(bw)}
	mw.enc.SetEscapeHTML(false)
	h.Version = 2
	if err := mw.enc.Encode(h); err != nil {
		return nil, err
	}
	return mw, nil
}

// Add writes one entry.
func (m *ManifestWriter) Add(e Entry) error { return m.enc.Encode(e) }

// Flush writes what is buffered.
func (m *ManifestWriter) Flush() error { return m.w.Flush() }

// ManifestReader reads a manifest line by line.
type ManifestReader struct {
	Header Header
	rc     io.ReadCloser
	dec    *json.Decoder
}

func newManifestReader(rc io.ReadCloser) (*ManifestReader, error) {
	dec := json.NewDecoder(bufio.NewReaderSize(rc, 64<<10))
	mr := &ManifestReader{rc: rc, dec: dec}
	if err := dec.Decode(&mr.Header); err != nil || mr.Header.Version != 2 {
		return nil, ErrDamaged
	}
	return mr, nil
}

// ReadManifest reads a manifest from plain lines.
func ReadManifest(r io.Reader) (*ManifestReader, error) {
	return newManifestReader(io.NopCloser(r))
}

// Next gives the next entry; io.EOF after the last.
func (m *ManifestReader) Next() (Entry, error) {
	var e Entry
	if err := m.dec.Decode(&e); err != nil {
		if err == io.EOF {
			return e, io.EOF
		}
		if errors.Is(err, ErrDamaged) {
			return e, ErrDamaged
		}
		var se *json.SyntaxError
		var ue *json.UnmarshalTypeError
		if errors.As(err, &se) || errors.As(err, &ue) || err == io.ErrUnexpectedEOF {
			return e, ErrDamaged
		}
		return e, err
	}
	if (e.Kind != "s" && e.Kind != "f") || !ValidHash(e.Hash) || e.Size < 0 || e.Name == "" {
		return e, ErrDamaged
	}
	return e, nil
}

// Each calls fn for every entry.
func (m *ManifestReader) Each(fn func(Entry) error) error {
	for {
		e, err := m.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if err := fn(e); err != nil {
			return err
		}
	}
}

// Close ends reading.
func (m *ManifestReader) Close() error { return m.rc.Close() }
