package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"lighthouse/internal/lang"
	"lighthouse/internal/objstore"
	"lighthouse/internal/store"
)

// poolBackend keeps the objects of a pool on a storage. What is written lands here first and is
// handed over by syncPool; what is read comes from here while it is here, otherwise from the
// storage. Manifests stay here as well and lie as a copy on the storage. On the storage the
// objects lie one folder level deep (objects/<area>/ab/<hash>), so that listing stays cheap.
type poolBackend struct {
	a      *App
	local  objstore.Local
	pool   string
	place  store.PoolPlace
	remote objstore.Backend
}

func (p *poolBackend) open(ctx context.Context) (objstore.Backend, error) {
	if p.remote != nil {
		return p.remote, nil
	}
	b, err := p.a.openStorage(ctx, p.place.StorageID)
	if err != nil {
		return nil, err
	}
	p.remote = b
	return b, nil
}

// remoteName turns a name of the pool into the name on the storage.
func (p *poolBackend) remoteName(name string) (string, bool) {
	rest, ok := strings.CutPrefix(name, p.pool+"/")
	if !ok {
		return "", false
	}
	parts := strings.Split(rest, "/")
	if len(parts) == 5 && parts[0] == "objects" {
		rest = strings.Join([]string{parts[0], parts[1], parts[2], parts[4]}, "/")
	}
	return p.place.Remote + "/" + rest, true
}

// localName turns a name on the storage into the name of the pool.
func (p *poolBackend) localName(name string) (string, bool) {
	rest, ok := strings.CutPrefix(name, p.place.Remote+"/")
	if !ok {
		return "", false
	}
	parts := strings.Split(rest, "/")
	if len(parts) == 4 && parts[0] == "objects" && len(parts[3]) >= 4 {
		rest = strings.Join([]string{parts[0], parts[1], parts[2], parts[3][2:4], parts[3]}, "/")
	}
	return p.pool + "/" + rest, true
}

func (p *poolBackend) Put(ctx context.Context, name string, r io.Reader) (int64, error) {
	return p.local.Put(ctx, name, r)
}

func (p *poolBackend) Open(ctx context.Context, name string) (io.ReadCloser, error) {
	if f, err := p.local.Open(ctx, name); err == nil {
		return f, nil
	}
	rn, ok := p.remoteName(name)
	if !ok {
		return nil, objstore.ErrName
	}
	b, err := p.open(ctx)
	if err != nil {
		return nil, err
	}
	return b.Open(ctx, rn)
}

func (p *poolBackend) Size(ctx context.Context, name string) (int64, error) {
	if n, err := p.local.Size(ctx, name); err == nil {
		return n, nil
	}
	rn, ok := p.remoteName(name)
	if !ok {
		return 0, objstore.ErrName
	}
	b, err := p.open(ctx)
	if err != nil {
		return 0, err
	}
	return b.Size(ctx, rn)
}

func (p *poolBackend) Remove(ctx context.Context, name string) error {
	if err := p.local.Remove(ctx, name); err != nil {
		return err
	}
	rn, ok := p.remoteName(name)
	if !ok {
		return objstore.ErrName
	}
	b, err := p.open(ctx)
	if err != nil {
		return err
	}
	return b.Remove(ctx, rn)
}

// List gives what lies here and on the storage; a name on both is given once.
func (p *poolBackend) List(ctx context.Context, dir string, fn func(name string, size int64) error) error {
	seen := map[string]bool{}
	if err := p.local.List(ctx, dir, func(name string, size int64) error {
		seen[name] = true
		return fn(name, size)
	}); err != nil {
		return err
	}
	rd, ok := p.remoteName(dir)
	if !ok {
		return objstore.ErrName
	}
	b, err := p.open(ctx)
	if err != nil {
		return err
	}
	return b.List(ctx, rd, func(name string, size int64) error {
		ln, ok := p.localName(name)
		if !ok || seen[ln] {
			return nil
		}
		return fn(ln, size)
	})
}

// listRemote gives what lies on the storage below a folder of the pool, by name of the pool.
func (p *poolBackend) listRemote(ctx context.Context, dir string) (map[string]int64, error) {
	rd, ok := p.remoteName(dir)
	if !ok {
		return nil, objstore.ErrName
	}
	b, err := p.open(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	err = b.List(ctx, rd, func(name string, size int64) error {
		if ln, ok := p.localName(name); ok {
			out[ln] = size
		}
		return nil
	})
	return out, err
}

// poolStore gives the object store of a pool: here, or on its storage.
func (a *App) poolStore(pool string) objstore.Store {
	local := objstore.Local{Root: a.poolsDir()}
	if place, ok := a.Store.PoolPlaceOf(pool); ok {
		return objstore.Store{B: &poolBackend{a: a, local: local, pool: pool, place: place}, Prefix: pool}
	}
	return objstore.Store{B: local, Prefix: pool}
}

// remotePool tells whether the objects of a pool lie on a storage.
func (a *App) remotePool(pool string) bool {
	_, ok := a.Store.PoolPlaceOf(pool)
	return ok
}

// storageName gives the name of the storage of a pool.
func (a *App) storageName(pool string) string {
	if place, ok := a.Store.PoolPlaceOf(pool); ok {
		if st, err := a.Store.Storage(place.StorageID); err == nil {
			return st.Name
		}
	}
	return ""
}

// PoolStorageNames gives the name of the storage of every pool that lies on one.
func (a *App) PoolStorageNames() map[string]string {
	out := map[string]string{}
	storages, err := a.Store.Storages()
	if err != nil {
		return out
	}
	for _, st := range storages {
		for _, pool := range a.Store.PoolsOfStorage(st.ID) {
			out[pool] = st.Name
		}
	}
	return out
}

// syncPool hands the objects and manifests of a pool that lie only here over to its storage;
// the objects are removed here afterwards, the manifests stay. The caller holds the lock of the
// pool. progress, when set, is told how far the transfer got.
func (a *App) syncPool(ctx context.Context, pool string, progress func(done, total int)) error {
	st := a.poolStore(pool)
	pb, ok := st.B.(*poolBackend)
	if !ok {
		return nil
	}
	remote, err := pb.open(ctx)
	if err != nil {
		a.Store.SetPoolBackupsPlace(pool, "pending", storageProblem(err))
		return err
	}
	pending, err := a.Store.PendingBackupObjects(pool)
	if err != nil {
		return err
	}
	backups, err := a.Store.BackupsOfPool(pool)
	if err != nil {
		return err
	}
	var points []store.Backup
	for _, b := range backups {
		if b.Status == "ok" && b.Format == 2 && b.Place == "pending" {
			points = append(points, b)
		}
	}
	total := len(pending) + len(points)
	fail := func(err error) error {
		a.Store.SetPoolBackupsPlace(pool, "pending", storageProblem(err))
		return err
	}
	for i, o := range pending {
		if progress != nil && i%25 == 0 {
			progress(i, total)
		}
		if ctx.Err() != nil {
			return fail(ctx.Err())
		}
		name := st.ObjectName(o.Hash, o.Sealed)
		rn, _ := pb.remoteName(name)
		f, err := pb.local.Open(ctx, name)
		if err != nil {
			// Not here: it either reached the storage before, or it is lost and comes with the next backup.
			if n, serr := remote.Size(ctx, rn); serr == nil && (o.Stored == 0 || n == o.Stored) {
				a.Store.MarkBackupObjectRemote(pool, o.Hash, o.Sealed)
			} else {
				a.Store.RemoveBackupObject(pool, o.Hash, o.Sealed)
			}
			continue
		}
		n, err := remote.Put(ctx, rn, f)
		f.Close()
		if err != nil {
			return fail(err)
		}
		if o.Stored != 0 && n != o.Stored {
			return fail(fmt.Errorf("%s: %d of %d bytes", o.Hash, n, o.Stored))
		}
		if err := a.Store.MarkBackupObjectRemote(pool, o.Hash, o.Sealed); err != nil {
			return fail(err)
		}
		pb.local.Remove(ctx, name)
	}
	for i, b := range points {
		if progress != nil {
			progress(len(pending)+i, total)
		}
		name := pool + "/points/" + filepath.Base(b.Folder) + ".lhm"
		f, err := pb.local.Open(ctx, name)
		if err != nil {
			return fail(err)
		}
		rn, _ := pb.remoteName(name)
		_, err = remote.Put(ctx, rn, f)
		f.Close()
		if err != nil {
			return fail(err)
		}
		a.Store.SetBackupPlace(b.ID, "remote", "")
	}
	if progress != nil {
		progress(total, total)
	}
	return nil
}

// syncPendingPools retries, in the background, the transfer of pools that wait for it.
func (a *App) syncPendingPools() {
	backups, err := a.Store.Backups("")
	if err != nil {
		return
	}
	pools := map[string]bool{}
	for _, b := range backups {
		if b.Place == "pending" && b.Status == "ok" {
			pools[b.Pool] = true
		}
	}
	for pool := range pools {
		if _, busy := a.poolSync.LoadOrStore(pool, true); busy {
			continue
		}
		a.workers.Add(1)
		go func(pool string) {
			defer a.workers.Done()
			defer a.poolSync.Delete(pool)
			lock := a.poolLock(pool)
			if !lock.TryLock() {
				return
			}
			defer lock.Unlock()
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Hour)
			defer cancel()
			go func() {
				select {
				case <-a.stop:
					cancel()
				case <-ctx.Done():
				}
			}()
			if err := a.syncPool(ctx, pool, nil); err != nil {
				a.Log.Warn("backup transfer to storage failed", "pool", pool, "err", err)
			}
		}(pool)
	}
}

// dropRemotePool removes what a pool left on its storage; true when nothing is left.
func (a *App) dropRemotePool(ctx context.Context, pool string) bool {
	st := a.poolStore(pool)
	pb, ok := st.B.(*poolBackend)
	if !ok {
		return true
	}
	remote, err := pb.open(ctx)
	if err != nil {
		return errors.Is(err, ErrStorageGone)
	}
	type remover interface {
		RemoveAll(ctx context.Context, dir string) error
	}
	if r, ok := remote.(remover); ok {
		if err := r.RemoveAll(ctx, pb.place.Remote); err != nil {
			a.Log.Warn("backup folder on storage not removed", "pool", pool, "err", err)
			return false
		}
	}
	return true
}

// checkRemoteBackup checks the objects of a backup on a storage by their presence and size,
// without reading them. Objects that are missing are forgotten.
func (a *App) checkRemoteBackup(ctx context.Context, b store.Backup, db, files []objstore.Entry) (bool, error) {
	st := a.poolStore(b.Pool)
	pb := st.B.(*poolBackend)
	listed, err := pb.listRemote(ctx, b.Pool+"/objects/"+objectArea(b.Encrypted))
	if err != nil {
		return false, err
	}
	damaged := false
	seen := map[string]bool{}
	for _, list := range [][]objstore.Entry{db, files} {
		for _, e := range list {
			if seen[e.Hash] {
				continue
			}
			seen[e.Hash] = true
			o, known := a.Store.BackupObjectOf(b.Pool, e.Hash, b.Encrypted)
			name := st.ObjectName(e.Hash, b.Encrypted)
			if known && !o.Remote {
				if _, err := pb.local.Size(ctx, name); err == nil {
					continue
				}
			} else if n, ok := listed[name]; known && ok && (o.Stored == 0 || n == o.Stored) {
				continue
			}
			damaged = true
			a.Store.RemoveBackupObject(b.Pool, e.Hash, b.Encrypted)
		}
	}
	return damaged, nil
}

func objectArea(sealed bool) string {
	if sealed {
		return "sealed"
	}
	return "plain"
}

// transferText says that the transfer of a pool to its storage is still to come, and why.
func (a *App) transferText(pool string, err error) string {
	return lang.Ref("jobs.backup_transfer_pending", lang.Params{"storage": a.storageName(pool), "error": lang.Render(storageProblem(err))})
}

// removeLocalPool removes what lies here of a pool.
func (a *App) removeLocalPool(pool string) {
	os.RemoveAll(filepath.Join(a.poolsDir(), pool))
}
