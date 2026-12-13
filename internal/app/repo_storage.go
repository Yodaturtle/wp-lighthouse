package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"lighthouse/internal/lang"
	"lighthouse/internal/store"
)

// The repository can keep a copy of its packages on a central storage. The packages stay here
// as well; one that is missing here, as after moving the instance, is fetched from the copy.

// repoSync lets one comparison with the storage run at a time; again: another one is wanted.
var repoSync struct {
	running atomic.Bool
	again   atomic.Bool
	mu      sync.Mutex
	last    RepositorySyncState
}

// RepositorySyncState is the result of the last comparison of the repository with its storage.
type RepositorySyncState struct {
	At       int64  `json:"at"`
	Uploaded int    `json:"uploaded"`
	Removed  int    `json:"removed"`
	Problem  string `json:"problem"`
	Running  bool   `json:"running"`
}

// RepositorySync tells how the last comparison with the storage went.
func (a *App) RepositorySync() RepositorySyncState {
	repoSync.mu.Lock()
	defer repoSync.mu.Unlock()
	s := repoSync.last
	s.Running = repoSync.running.Load()
	return s
}

func (a *App) repoFolder() string { return a.storageFolder() + "/repository" }

func (a *App) repoRemoteName(v store.PluginVersion) string {
	return a.repoFolder() + "/" + v.Slug + "/" + v.Filename
}

// startRepositorySync compares the repository with its storage in the background.
func (a *App) startRepositorySync() {
	if _, ok := a.Store.RepositoryStorage(); !ok {
		return
	}
	if !repoSync.running.CompareAndSwap(false, true) {
		repoSync.again.Store(true)
		return
	}
	a.workers.Add(1)
	go func() {
		defer a.workers.Done()
		for {
			repoSync.again.Store(false)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
			go func() {
				select {
				case <-a.stop:
					cancel()
				case <-ctx.Done():
				}
			}()
			state := a.syncRepository(ctx)
			cancel()
			repoSync.mu.Lock()
			repoSync.last = state
			repoSync.mu.Unlock()
			a.Events.Publish("storages")
			if !repoSync.again.Load() {
				break
			}
		}
		repoSync.running.Store(false)
		if repoSync.again.Load() {
			a.startRepositorySync()
		}
	}()
}

// SyncRepositoryNow starts a comparison of the repository with its storage.
func (a *App) SyncRepositoryNow() { a.startRepositorySync() }

// syncRepository hands the packages of this repository that the storage lacks over to it and
// removes the ones there that the repository no longer has.
func (a *App) syncRepository(ctx context.Context) RepositorySyncState {
	state := RepositorySyncState{At: a.Clock().Unix()}
	st, ok := a.Store.RepositoryStorage()
	if !ok {
		return state
	}
	b, err := a.openStorage(ctx, st.ID)
	if err != nil {
		state.Problem = storageProblem(err)
		return state
	}
	remote := map[string]int64{}
	if err := b.List(ctx, a.repoFolder(), func(name string, size int64) error {
		remote[name] = size
		return nil
	}); err != nil {
		state.Problem = storageProblem(err)
		return state
	}
	versions, err := a.Store.AllVersions()
	if err != nil {
		state.Problem = storageProblem(err)
		return state
	}
	wanted := map[string]bool{}
	for _, v := range versions {
		if v.RemoteID != 0 || !safePathPart(v.Slug) || !safePathPart(v.Filename) {
			continue
		}
		name := a.repoRemoteName(v)
		wanted[name] = true
		if size, ok := remote[name]; ok && size == v.Size {
			continue
		}
		f, err := os.Open(a.PackagePath(v))
		if err != nil {
			continue
		}
		_, err = b.Put(ctx, name, f)
		f.Close()
		if err != nil {
			state.Problem = storageProblem(err)
			return state
		}
		state.Uploaded++
	}
	for name := range remote {
		if !wanted[name] {
			if err := b.Remove(ctx, name); err == nil {
				state.Removed++
			}
		}
	}
	return state
}

// packageFromStorage fetches a package that is missing here from the copy on the storage and
// checks it against the version.
func (a *App) packageFromStorage(ctx context.Context, v store.PluginVersion) (string, error) {
	missing := Fail(http.StatusNotFound, "PACKAGE", "errors.package_missing")
	st, ok := a.Store.RepositoryStorage()
	if !ok || !safePathPart(v.Slug) || !safePathPart(v.Filename) {
		return "", missing
	}
	a.fetchMu.Lock()
	defer a.fetchMu.Unlock()
	path := a.PackagePath(v)
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	b, err := a.openStorage(ctx, st.ID)
	if err != nil {
		return "", missing
	}
	rc, err := b.Open(ctx, a.repoRemoteName(v))
	if err != nil {
		return "", missing
	}
	defer rc.Close()
	if err := os.MkdirAll(a.packageDir(v.Slug), 0o750); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(a.packageDir(v.Slug), ".fetch-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, sum), io.LimitReader(rc, v.Size+1))
	tmp.Close()
	if err != nil || n != v.Size || hex.EncodeToString(sum.Sum(nil)) != v.SHA256 {
		a.Store.Audit(systemActor, "", "storage.repository_fetch", st.Name, lang.Ref("auditlog.package_mismatch", lang.Params{"slug": v.Slug, "version": v.Version}))
		return "", missing
	}
	if err := os.Chmod(tmp.Name(), 0o640); err != nil {
		return "", err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return "", err
	}
	a.Store.Audit(systemActor, "", "storage.repository_fetch", st.Name, lang.Ref("auditlog.package_fetched", lang.Params{"slug": v.Slug, "version": v.Version}))
	return filepath.Clean(path), nil
}
