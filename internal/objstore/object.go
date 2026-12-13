package objstore

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash"
	"io"

	"github.com/klauspost/compress/zstd"
	"golang.org/x/crypto/chacha20poly1305"
)

// An encoded file begins with a magic, a version and flags. Its content is compressed with
// zstd; with a key the compressed stream is sealed with XChaCha20-Poly1305 in chunks of 64 KiB.
// Every chunk is bound to the name of the file, to its position and to whether it is the last
// one, so chunks can be neither swapped nor cut off nor moved into another file.
const (
	magic       = "LHO1"
	flagZstd    = 1
	flagSealed  = 2
	chunkSize   = 64 << 10
	prefixSize  = 16
	maxWindow   = 64 << 20
	KeySize     = chacha20poly1305.KeySize
	headerPlain = len(magic) + 1
)

// ErrDamaged: a file does not hold what its name or its seal says.
var ErrDamaged = errors.New("objstore: content damaged")

// ErrKey: a sealed file needs a key, or the key does not open it.
var ErrKey = errors.New("objstore: key missing or wrong")

// Encoder compresses and, with a key, seals what is written to it.
type Encoder struct {
	out    io.Writer
	zw     *zstd.Encoder
	seal   *sealWriter
	closed bool
}

// NewEncoder writes the header and returns an encoder; id is the name the content is bound to.
func NewEncoder(out io.Writer, key []byte, id string) (*Encoder, error) {
	flags := byte(flagZstd)
	if key != nil {
		flags |= flagSealed
	}
	if _, err := out.Write(append([]byte(magic), flags)); err != nil {
		return nil, err
	}
	e := &Encoder{out: out}
	target := out
	if key != nil {
		aead, err := chacha20poly1305.NewX(key)
		if err != nil {
			return nil, ErrKey
		}
		prefix := make([]byte, prefixSize)
		if _, err := rand.Read(prefix); err != nil {
			return nil, err
		}
		if _, err := out.Write(prefix); err != nil {
			return nil, err
		}
		e.seal = &sealWriter{out: out, aead: aead, prefix: prefix, ad: binding(id), buf: make([]byte, 0, chunkSize+1)}
		target = e.seal
	}
	zw, err := zstd.NewWriter(target, zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(1<<22), zstd.WithEncoderLevel(zstd.SpeedDefault))
	if err != nil {
		return nil, err
	}
	e.zw = zw
	return e, nil
}

func (e *Encoder) Write(p []byte) (int, error) { return e.zw.Write(p) }

// Close ends the compressed stream and seals its last chunk.
func (e *Encoder) Close() error {
	if e.closed {
		return nil
	}
	e.closed = true
	if err := e.zw.Close(); err != nil {
		return err
	}
	if e.seal != nil {
		return e.seal.finish()
	}
	return nil
}

// binding is what every chunk of a sealed file is bound to besides its position.
func binding(id string) []byte { return append([]byte("lighthouse-object\x00"), id...) }

func nonce(prefix []byte, counter uint64, last bool) []byte {
	n := make([]byte, chacha20poly1305.NonceSizeX)
	copy(n, prefix)
	var c [8]byte
	binary.BigEndian.PutUint64(c[:], counter)
	copy(n[prefixSize:], c[1:])
	if last {
		n[len(n)-1] = 1
	}
	return n
}

type sealWriter struct {
	out  io.Writer
	aead interface {
		Seal(dst, nonce, plaintext, ad []byte) []byte
	}
	prefix  []byte
	ad      []byte
	buf     []byte
	counter uint64
}

// Write keeps up to one chunk back: a full chunk is sealed as not the last only once more follows.
func (s *sealWriter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		room := chunkSize + 1 - len(s.buf)
		take := min(room, len(p))
		s.buf = append(s.buf, p[:take]...)
		p = p[take:]
		if len(s.buf) > chunkSize {
			if err := s.flush(s.buf[:chunkSize], false); err != nil {
				return 0, err
			}
			rest := s.buf[chunkSize]
			s.buf = append(s.buf[:0], rest)
		}
	}
	return n, nil
}

func (s *sealWriter) flush(chunk []byte, last bool) error {
	if s.counter >= 1<<56 {
		return errors.New("objstore: file too large")
	}
	sealed := s.aead.Seal(nil, nonce(s.prefix, s.counter, last), chunk, s.ad)
	s.counter++
	_, err := s.out.Write(sealed)
	return err
}

func (s *sealWriter) finish() error { return s.flush(s.buf, true) }

// openReader reads a sealed stream chunk by chunk and fails on any change.
type openReader struct {
	in   io.Reader
	aead interface {
		Open(dst, nonce, ciphertext, ad []byte) ([]byte, error)
	}
	prefix  []byte
	ad      []byte
	counter uint64
	buf     []byte
	plain   []byte
	ended   bool
	err     error
}

func (o *openReader) Read(p []byte) (int, error) {
	for len(o.plain) == 0 {
		if o.err != nil {
			return 0, o.err
		}
		if o.ended {
			return 0, io.EOF
		}
		o.next()
	}
	n := copy(p, o.plain)
	o.plain = o.plain[n:]
	return n, nil
}

func (o *openReader) next() {
	size := chunkSize + 16
	if len(o.buf) < size+1 {
		o.buf = append(o.buf, make([]byte, size+1-len(o.buf))...)
	}
	// The byte after a full chunk, read ahead before, comes first.
	have := 0
	if o.counter > 0 {
		have = 1
	}
	n, err := io.ReadFull(o.in, o.buf[have:size+1])
	n += have
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		o.err = err
		return
	}
	last := n <= size
	end := min(n, size)
	if end < 16 {
		o.err = ErrDamaged
		return
	}
	plain, oerr := o.aead.Open(nil, nonce(o.prefix, o.counter, last), o.buf[:end], o.ad)
	if oerr != nil {
		o.err = ErrDamaged
		return
	}
	o.counter++
	if last {
		o.ended = true
	} else {
		o.buf[0] = o.buf[size]
	}
	o.plain = plain
}

// Decoder reads the content of an encoded file.
type Decoder struct {
	zr  *zstd.Decoder
	src *trackReader
}

// trackReader remembers the error of the reader below, to tell a failing storage from damaged content.
type trackReader struct {
	r   io.Reader
	err error
}

func (t *trackReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if err != nil && err != io.EOF {
		t.err = err
	}
	return n, err
}

// NewDecoder reads the header and returns the content; a sealed file needs its key.
func NewDecoder(in io.Reader, key []byte, id string) (*Decoder, error) {
	head := make([]byte, headerPlain)
	if _, err := io.ReadFull(in, head); err != nil || string(head[:len(magic)]) != magic {
		return nil, ErrDamaged
	}
	flags := head[len(magic)]
	if flags&^(flagZstd|flagSealed) != 0 || flags&flagZstd == 0 {
		return nil, ErrDamaged
	}
	var src io.Reader = in
	if flags&flagSealed != 0 {
		if key == nil {
			return nil, ErrKey
		}
		aead, err := chacha20poly1305.NewX(key)
		if err != nil {
			return nil, ErrKey
		}
		prefix := make([]byte, prefixSize)
		if _, err := io.ReadFull(in, prefix); err != nil {
			return nil, ErrDamaged
		}
		src = &openReader{in: in, aead: aead, prefix: prefix, ad: binding(id)}
	}
	track := &trackReader{r: src}
	zr, err := zstd.NewReader(track, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(maxWindow), zstd.WithDecoderLowmem(true))
	if err != nil {
		return nil, err
	}
	return &Decoder{zr: zr, src: track}, nil
}

// Read gives the content; a failing storage keeps its error, anything else is damage.
func (d *Decoder) Read(p []byte) (int, error) {
	n, err := d.zr.Read(p)
	if err != nil && err != io.EOF {
		if d.src.err != nil && !errors.Is(d.src.err, ErrDamaged) {
			return n, d.src.err
		}
		return n, ErrDamaged
	}
	return n, err
}

// Close frees the decoder.
func (d *Decoder) Close() error {
	d.zr.Close()
	return nil
}

// IsSealed tells from the first bytes of an encoded file whether it is sealed.
func IsSealed(head []byte) bool {
	return len(head) >= headerPlain && string(head[:len(magic)]) == magic && head[len(magic)]&flagSealed != 0
}

// HashReader checks content against its SHA-256 when it ends.
type HashReader struct {
	r    io.Reader
	h    hash.Hash
	want []byte
	n    int64
	max  int64
}

// NewHashReader reads r and fails at its end unless the content has the given hash and at most max bytes (0: no bound).
func NewHashReader(r io.Reader, hexHash string, max int64) (*HashReader, error) {
	want, err := hex.DecodeString(hexHash)
	if err != nil || len(want) != sha256.Size {
		return nil, ErrDamaged
	}
	return &HashReader{r: r, h: sha256.New(), want: want, max: max}, nil
}

func (h *HashReader) Read(p []byte) (int, error) {
	n, err := h.r.Read(p)
	h.h.Write(p[:n])
	h.n += int64(n)
	if h.max > 0 && h.n > h.max {
		return n, ErrDamaged
	}
	if err == io.EOF && subtle.ConstantTimeCompare(h.h.Sum(nil), h.want) != 1 {
		return n, ErrDamaged
	}
	return n, err
}

// Encode returns the encoded form of a small content in memory.
func Encode(content []byte, key []byte, id string) ([]byte, error) {
	var buf bytes.Buffer
	e, err := NewEncoder(&buf, key, id)
	if err != nil {
		return nil, err
	}
	if _, err := e.Write(content); err != nil {
		return nil, err
	}
	if err := e.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
