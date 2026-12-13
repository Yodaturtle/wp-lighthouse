// Package objstore keeps backups as objects named by the SHA-256 of their content, each stored
// once, and as manifests that list every entry of a backup point. A point needs no other point
// to be restored; content shared by several points lies there once.
package objstore

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Backend is where objects and manifests lie: a folder of this machine or a remote storage.
// Names are relative, use "/" and never leave the backend.
type Backend interface {
	// Put stores a file under a name; readers see it only once it is complete.
	Put(ctx context.Context, name string, r io.Reader) (int64, error)
	// Open reads a file; a missing one gives fs.ErrNotExist.
	Open(ctx context.Context, name string) (io.ReadCloser, error)
	// Size tells the size of a file; a missing one gives fs.ErrNotExist.
	Size(ctx context.Context, name string) (int64, error)
	// Remove deletes a file; a missing one is no error.
	Remove(ctx context.Context, name string) error
	// List calls fn for every file below a folder, with its name and size.
	List(ctx context.Context, dir string, fn func(name string, size int64) error) error
}

// ErrName: a name that is not a plain relative path.
var ErrName = errors.New("objstore: invalid name")

// CleanName tells whether a name is a plain relative path below the root of a backend.
func CleanName(name string) bool {
	if name == "" || len(name) > 512 || strings.HasPrefix(name, "/") || strings.ContainsAny(name, "\\\x00:") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." || strings.HasPrefix(part, ".tmp-") {
			return false
		}
	}
	return true
}

// Local keeps the files in a folder of this machine.
type Local struct{ Root string }

func (l Local) path(name string) (string, error) {
	if !CleanName(name) {
		return "", ErrName
	}
	return filepath.Join(l.Root, filepath.FromSlash(name)), nil
}

// Put writes into a temporary file next to the target and renames it when it is complete and synced.
func (l Local) Put(ctx context.Context, name string, r io.Reader) (int64, error) {
	path, err := l.path(name)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return 0, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-")
	if err != nil {
		return 0, err
	}
	done := false
	defer func() {
		if !done {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	n, err := io.Copy(tmp, ctxReader{ctx, r})
	if err != nil {
		return n, err
	}
	if err := tmp.Sync(); err != nil {
		return n, err
	}
	if err := tmp.Close(); err != nil {
		return n, err
	}
	if err := os.Chmod(tmp.Name(), 0o640); err != nil {
		return n, err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return n, err
	}
	done = true
	return n, nil
}

func (l Local) Open(_ context.Context, name string) (io.ReadCloser, error) {
	path, err := l.path(name)
	if err != nil {
		return nil, err
	}
	return os.Open(path)
}

func (l Local) Size(_ context.Context, name string) (int64, error) {
	path, err := l.path(name)
	if err != nil {
		return 0, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() {
		return 0, fs.ErrNotExist
	}
	return info.Size(), nil
}

func (l Local) Remove(_ context.Context, name string) error {
	path, err := l.path(name)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// List walks a folder; temporary files of unfinished writes are left out.
func (l Local) List(ctx context.Context, dir string, fn func(name string, size int64) error) error {
	base, err := l.path(dir)
	if err != nil {
		return err
	}
	err = filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() || !d.Type().IsRegular() || strings.HasPrefix(d.Name(), ".tmp-") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(l.Root, path)
		if err != nil {
			return err
		}
		return fn(filepath.ToSlash(rel), info.Size())
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// RemoveStale deletes temporary files of writes that never finished.
func (l Local) RemoveStale(dir string) {
	base, err := l.path(dir)
	if err != nil {
		return
	}
	filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasPrefix(d.Name(), ".tmp-") {
			os.Remove(path)
		}
		return nil
	})
}

// ctxReader stops a copy when its context ends.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
