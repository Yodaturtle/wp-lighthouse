package app

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lighthouse/internal/lang"
	"lighthouse/internal/objstore"
	"lighthouse/internal/store"
)

// Backups of format 2 lie as objects named by the SHA-256 of their content and as a manifest per
// backup that lists every entry. The backups of one site share a pool: content that several of
// them hold lies there once. A backup needs no other one to be restored; its archives are put
// together from its manifest when they are downloaded or played back.

// poolsDir holds the pools; backupWorkDir the archives put together for a download or a restore.
func (a *App) poolsDir() string      { return filepath.Join(a.Cfg.DataDir, "backup-pools") }
func (a *App) backupWorkDir() string { return filepath.Join(a.Cfg.DataDir, "backup-work") }

var poolPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// poolOf is the pool of the backups of a site; a backup without a usable site id gets its own.
func poolOf(siteID, folder string) string {
	if poolPattern.MatchString(siteID) {
		return siteID
	}
	return "u-" + folder
}

// poolLock lets one backup, removal or check work on a pool at a time.
func (a *App) poolLock(pool string) *sync.Mutex {
	m, _ := a.poolLocks.LoadOrStore(pool, &sync.Mutex{})
	return m.(*sync.Mutex)
}

// poolKey gives the key that seals the objects of a pool; with create a pool without one gets one.
func (a *App) poolKey(pool string, create bool) ([]byte, error) {
	secret := a.Store.BackupKey(pool)
	if secret == "" {
		if !create {
			return nil, objstore.ErrKey
		}
		raw := make([]byte, objstore.KeySize)
		if _, err := rand.Read(raw); err != nil {
			return nil, err
		}
		sealed, err := a.Keys.Encrypt(base64.StdEncoding.EncodeToString(raw))
		if err != nil {
			return nil, err
		}
		if secret, err = a.Store.SetBackupKey(pool, sealed); err != nil {
			return nil, err
		}
	}
	text, err := a.Keys.Decrypt(secret)
	if err != nil {
		return nil, err
	}
	key, err := base64.StdEncoding.DecodeString(text)
	if err != nil || len(key) != objstore.KeySize {
		return nil, objstore.ErrKey
	}
	return key, nil
}

// keyOf gives the key a backup needs; nil for an unsealed one.
func (a *App) keyOf(b store.Backup) ([]byte, error) {
	if !b.Encrypted {
		return nil, nil
	}
	return a.poolKey(b.Pool, false)
}

// ingest takes contents into a pool: a content the pool holds already is not stored again.
type ingest struct {
	a      *App
	ctx    context.Context
	pool   string
	st     objstore.Store
	key    []byte
	sealed bool
	added  int64
	known  map[string]int64
	// remote: the pool lies on a storage; the objects handed over there are taken as present.
	remote bool
}

func (a *App) newIngest(ctx context.Context, pool string, sealed bool) (*ingest, error) {
	in := &ingest{a: a, ctx: ctx, pool: pool, st: a.poolStore(pool), sealed: sealed, known: map[string]int64{}, remote: a.remotePool(pool)}
	if sealed {
		key, err := a.poolKey(pool, true)
		if err != nil {
			return nil, err
		}
		in.key = key
	}
	if err := os.MkdirAll(a.backupWorkDir(), 0o700); err != nil {
		return nil, err
	}
	return in, nil
}

// has tells whether the pool holds a content, and its size.
func (in *ingest) has(hash string) (int64, bool) {
	if n, ok := in.known[hash]; ok {
		return n, true
	}
	o, ok := in.a.Store.BackupObjectOf(in.pool, hash, in.sealed)
	if ok {
		in.known[hash] = o.Size
	}
	return o.Size, ok
}

// memLimit: a content up to this size is held in memory on its way into the pool.
const memLimit = 8 << 20

// put takes a content of at most max bytes and returns its hash and size.
func (in *ingest) put(r io.Reader, max int64) (string, int64, error) {
	head := make([]byte, 0, 64<<10)
	buf := bytes.NewBuffer(head)
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(buf, hash), io.LimitReader(r, memLimit+1))
	if err != nil {
		return "", 0, err
	}
	if n <= memLimit {
		return in.store(hex.EncodeToString(hash.Sum(nil)), n, func() (io.Reader, func(), error) {
			return bytes.NewReader(buf.Bytes()), func() {}, nil
		})
	}
	tmp, err := os.CreateTemp(in.a.backupWorkDir(), "put-")
	if err != nil {
		return "", 0, err
	}
	defer func() { tmp.Close(); os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		return "", 0, err
	}
	rest, err := io.Copy(io.MultiWriter(tmp, hash), r)
	if err != nil {
		return "", 0, err
	}
	n += rest
	if max > 0 && n > max {
		return "", 0, objstore.ErrDamaged
	}
	return in.store(hex.EncodeToString(hash.Sum(nil)), n, func() (io.Reader, func(), error) {
		f, err := os.Open(tmp.Name())
		if err != nil {
			return nil, nil, err
		}
		return f, func() { f.Close() }, nil
	})
}

// putFile takes the content of a file of the work folder.
func (in *ingest) putFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	return in.put(f, 0)
}

func (in *ingest) store(hash string, size int64, open func() (io.Reader, func(), error)) (string, int64, error) {
	if _, ok := in.has(hash); ok {
		return hash, size, nil
	}
	r, done, err := open()
	if err != nil {
		return "", 0, err
	}
	stored, err := in.st.PutObject(in.ctx, hash, in.key, r)
	done()
	if err != nil {
		return "", 0, err
	}
	if err := in.a.Store.AddBackupObject(in.pool, store.BackupObject{Hash: hash, Sealed: in.sealed, Size: size, Stored: stored}); err != nil {
		return "", 0, err
	}
	in.known[hash] = size
	in.added += stored
	return hash, size, nil
}

// putDump takes a whole SQL dump into the pool in pieces: the head, one piece per table and the
// tail with views and triggers, cut where the dump of the connector starts a table. A dump cut
// like this holds the same pieces as an incremental backup of the same state.
func (in *ingest) putDump(r io.Reader) ([]objstore.Entry, error) {
	br := bufio.NewReaderSize(r, 256<<10)
	var out []objstore.Entry
	var seg *os.File
	name := "#head"
	inTables := false
	var pending string
	flush := func() error {
		if seg == nil {
			return nil
		}
		path := seg.Name()
		if err := seg.Close(); err != nil {
			os.Remove(path)
			return err
		}
		seg = nil
		hash, size, err := in.putFile(path)
		os.Remove(path)
		if err != nil {
			return err
		}
		out = append(out, objstore.Entry{Kind: "s", Name: name, Hash: hash, Size: size})
		return nil
	}
	write := func(text string) error {
		if seg == nil {
			f, err := os.CreateTemp(in.a.backupWorkDir(), "sql-")
			if err != nil {
				return err
			}
			seg = f
		}
		_, err := io.WriteString(seg, text)
		return err
	}
	for {
		line, err := br.ReadString('\n')
		if line != "" {
			// A table starts with its comment line and the line that drops it.
			if pending != "" {
				if strings.HasPrefix(line, "DROP TABLE IF EXISTS ") {
					if err := flush(); err != nil {
						return nil, err
					}
					name = strings.Fields(strings.TrimPrefix(pending, "-- "))[0]
					inTables = true
				}
				if err := write(pending); err != nil {
					return nil, err
				}
				pending = ""
			}
			switch {
			case strings.HasPrefix(line, "-- ") && len(strings.Fields(line)) >= 2 && name != "#tail":
				pending = line
				continue
			case inTables && name != "#tail" && (strings.HasPrefix(line, "DROP VIEW IF EXISTS ") || strings.HasPrefix(line, "DELIMITER ;;") || strings.TrimRight(line, "\r\n") == "SET FOREIGN_KEY_CHECKS=1;"):
				if err := flush(); err != nil {
					return nil, err
				}
				name = "#tail"
			}
			if err := write(line); err != nil {
				return nil, err
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			if seg != nil {
				seg.Close()
				os.Remove(seg.Name())
			}
			return nil, err
		}
	}
	if pending != "" {
		if err := write(pending); err != nil {
			return nil, err
		}
	}
	if err := flush(); err != nil {
		return nil, err
	}
	return out, nil
}

// confirm checks that every object a manifest names lies in the pool; the ones that are missing
// are forgotten, so the next backup brings them again. On a storage the objects that were handed
// over are taken as present: the regular check looks at them.
func (in *ingest) confirm(entries []objstore.Entry) []string {
	var missing []string
	checked := map[string]bool{}
	for _, e := range entries {
		if checked[e.Hash] {
			continue
		}
		checked[e.Hash] = true
		if in.remote {
			if o, ok := in.a.Store.BackupObjectOf(in.pool, e.Hash, in.sealed); ok && o.Remote {
				continue
			}
		}
		if _, ok := in.st.StoredSize(in.ctx, e.Hash, in.sealed); !ok {
			missing = append(missing, e.Hash)
			in.a.Store.RemoveBackupObject(in.pool, e.Hash, in.sealed)
		}
	}
	return missing
}

// writePoint stores the manifest of a backup.
func (in *ingest) writePoint(folder string, h objstore.Header, db, files []objstore.Entry) error {
	pr, pw := io.Pipe()
	go func() {
		mw, err := objstore.NewManifestWriter(pw, h)
		if err == nil {
			for _, list := range [][]objstore.Entry{db, files} {
				for _, e := range list {
					if err = mw.Add(e); err != nil {
						break
					}
				}
			}
			if err == nil {
				err = mw.Flush()
			}
		}
		pw.CloseWithError(err)
	}()
	_, err := in.st.PutManifest(in.ctx, folder, in.key, pr)
	pr.CloseWithError(err)
	return err
}

// contentDigest identifies what a list of entries holds; the same content gives the same digest
// however it arrived.
func contentDigest(entries []objstore.Entry, sorted bool) string {
	list := entries
	if sorted {
		list = slices.Clone(entries)
		sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	}
	h := sha256.New()
	for _, e := range list {
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00%d\n", e.Kind, e.Name, e.Hash, e.Size)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func sumSizes(entries []objstore.Entry) int64 {
	var n int64
	for _, e := range entries {
		n += e.Size
	}
	return n
}

// readPoint reads the manifest of a backup of format 2 into its header and entries.
func (a *App) readPoint(ctx context.Context, b store.Backup) (objstore.Header, []objstore.Entry, []objstore.Entry, error) {
	key, err := a.keyOf(b)
	if err != nil {
		return objstore.Header{}, nil, nil, err
	}
	mr, err := a.poolStore(b.Pool).OpenManifest(ctx, filepath.Base(b.Folder), key)
	if err != nil {
		return objstore.Header{}, nil, nil, err
	}
	defer mr.Close()
	var db, files []objstore.Entry
	err = mr.Each(func(e objstore.Entry) error {
		if e.Kind == "s" {
			db = append(db, e)
		} else {
			if !archivePath(e.Name) {
				return objstore.ErrDamaged
			}
			files = append(files, e)
		}
		return nil
	})
	return mr.Header, db, files, err
}

// reference is what the newest usable backup of a pool holds, to take over what did not change.
type reference struct {
	files  map[string]objstore.Entry
	tables map[string]objstore.Entry
	hasDB  bool
}

// referenceOf reads the newest complete backup of a pool with the same sealing. Only entries
// whose objects the pool still holds count.
func (a *App) referenceOf(ctx context.Context, pool string, sealed bool) *reference {
	backups, err := a.Store.BackupsOfPool(pool)
	if err != nil {
		return nil
	}
	for _, b := range backups {
		if b.Format != 2 || b.Status != "ok" || b.Damaged || b.Encrypted != sealed {
			continue
		}
		_, db, files, err := a.readPoint(ctx, b)
		if err != nil {
			continue
		}
		ref := &reference{files: map[string]objstore.Entry{}, tables: map[string]objstore.Entry{}, hasDB: len(db) > 0}
		for _, e := range files {
			if _, ok := a.Store.BackupObjectOf(pool, e.Hash, sealed); ok {
				ref.files[e.Name] = e
			}
		}
		for _, e := range db {
			if _, ok := a.Store.BackupObjectOf(pool, e.Hash, sealed); ok && e.Check != "" {
				ref.tables[e.Name] = e
			}
		}
		return ref
	}
	return nil
}

// collectPool removes the objects of a pool no manifest names any more. Nothing is removed while
// a backup of the pool runs, or when a manifest cannot be read: in doubt everything is kept.
func (a *App) collectPool(pool string) {
	if !poolPattern.MatchString(pool) {
		return
	}
	lock := a.poolLock(pool)
	lock.Lock()
	defer lock.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	backups, err := a.Store.BackupsOfPool(pool)
	if err != nil {
		return
	}
	used := map[bool]map[string]bool{false: {}, true: {}}
	points := 0
	for _, b := range backups {
		if b.Status == "running" {
			return
		}
		if b.Format != 2 || b.Status != "ok" {
			continue
		}
		points++
		_, db, files, err := a.readPoint(ctx, b)
		if err != nil {
			a.Log.Warn("backup manifest unreadable, nothing removed", "pool", pool, "backup", b.ID, "err", err)
			return
		}
		for _, list := range [][]objstore.Entry{db, files} {
			for _, e := range list {
				used[b.Encrypted][e.Hash] = true
			}
		}
	}
	st := a.poolStore(pool)
	if points == 0 {
		if !a.dropRemotePool(ctx, pool) {
			return
		}
		a.removeLocalPool(pool)
		a.Store.DropPool(pool)
		return
	}
	var gone []store.BackupObject
	a.Store.BackupObjects(pool, func(o store.BackupObject) {
		if !used[o.Sealed][o.Hash] {
			gone = append(gone, o)
		}
	})
	for _, o := range gone {
		if err := st.RemoveObject(ctx, o.Hash, o.Sealed); err == nil {
			a.Store.RemoveBackupObject(pool, o.Hash, o.Sealed)
		}
	}
	// Objects of writes that were cut off, and objects nobody knows of.
	for _, sealed := range []bool{false, true} {
		var orphans []string
		st.ListObjects(ctx, sealed, func(hash string, _ int64) error {
			if !used[sealed][hash] {
				if _, ok := a.Store.BackupObjectOf(pool, hash, sealed); !ok {
					orphans = append(orphans, hash)
				}
			}
			return nil
		})
		for _, h := range orphans {
			st.RemoveObject(ctx, h, sealed)
		}
	}
	if pb, ok := st.B.(*poolBackend); ok {
		// Manifests on the storage whose backup is gone.
		known := map[string]bool{}
		for _, b := range backups {
			known[pool+"/points/"+filepath.Base(b.Folder)+".lhm"] = true
		}
		if listed, err := pb.listRemote(ctx, pool+"/points"); err == nil {
			for name := range listed {
				if !known[name] {
					pb.Remove(ctx, name)
				}
			}
		}
	}
	objstore.Local{Root: a.poolsDir()}.RemoveStale(pool)
}

// dropBackup removes a backup with what lies of it; for format 2 its manifest, the objects
// follow when the pool is collected.
func (a *App) dropBackup(b store.Backup) {
	if b.Format == 2 {
		lock := a.poolLock(b.Pool)
		lock.Lock()
		a.poolStore(b.Pool).RemoveManifest(context.Background(), filepath.Base(b.Folder))
		a.Store.DeleteBackup(b.ID)
		lock.Unlock()
		a.forgetBuilt(b.ID)
		return
	}
	if b.Folder != "" {
		os.RemoveAll(filepath.Join(a.backupDir(), filepath.Base(b.Folder)))
	}
	a.Store.DeleteBackup(b.ID)
	a.forgetBuilt(b.ID)
}

// CheckBackup reads every object of a backup and compares it with its hash. Objects that are
// missing or damaged are forgotten, so the next backup that brings them repairs the pool. On a
// storage, without full, the objects are only looked for, with their size, not read.
func (a *App) CheckBackup(ctx context.Context, b store.Backup, full bool) (bool, error) {
	if b.Format != 2 || b.Status != "ok" {
		return false, nil
	}
	lock := a.poolLock(b.Pool)
	lock.Lock()
	defer lock.Unlock()
	if current, err := a.Store.Backup(b.ID); err != nil || current.Status != "ok" {
		return false, err
	}
	key, err := a.keyOf(b)
	if err != nil {
		a.Store.MarkBackupChecked(b.ID, true, a.Clock().Unix())
		return true, nil
	}
	_, db, files, err := a.readPoint(ctx, b)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		a.Store.MarkBackupChecked(b.ID, true, a.Clock().Unix())
		return true, nil
	}
	st := a.poolStore(b.Pool)
	damaged := false
	_, remote := st.B.(*poolBackend)
	if remote && !full {
		damaged, err = a.checkRemoteBackup(ctx, b, db, files)
		if err != nil {
			// The storage cannot be reached: that says nothing about the backup.
			return false, err
		}
		a.finishCheck(b, damaged)
		return damaged, nil
	}
	seen := map[string]bool{}
	for _, list := range [][]objstore.Entry{db, files} {
		for _, e := range list {
			if seen[e.Hash] {
				continue
			}
			seen[e.Hash] = true
			rc, err := st.OpenObject(ctx, e.Hash, b.Encrypted, key, e.Size)
			if err == nil {
				_, err = io.Copy(io.Discard, rc)
				rc.Close()
			}
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			if err != nil {
				if remote && !objstore.Missing(err) && !errors.Is(err, objstore.ErrDamaged) {
					// The storage did not answer: that says nothing about the backup.
					return false, err
				}
				damaged = true
				if errors.Is(err, objstore.ErrDamaged) {
					st.RemoveObject(ctx, e.Hash, b.Encrypted)
				}
				a.Store.RemoveBackupObject(b.Pool, e.Hash, b.Encrypted)
			}
		}
	}
	a.finishCheck(b, damaged)
	return damaged, nil
}

// finishCheck notes the result of checking a backup.
func (a *App) finishCheck(b store.Backup, damaged bool) {
	a.Store.MarkBackupChecked(b.ID, damaged, a.Clock().Unix())
	if damaged {
		a.forgetBuilt(b.ID)
		a.Store.Audit(systemActor, "", "backup.damaged", b.SiteName, lang.DateTime(time.Unix(b.CreatedAt, 0)))
	}
}

// StartBackupCheck checks one backup in the background; false while a check runs.
func (a *App) StartBackupCheck(b store.Backup) bool {
	if !a.built.checking.CompareAndSwap(false, true) {
		return false
	}
	a.built.checkingID.Store(b.ID)
	a.workers.Add(1)
	go func() {
		defer a.workers.Done()
		defer a.built.checking.Store(false)
		defer a.built.checkingID.Store(0)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
		defer cancel()
		go func() {
			select {
			case <-a.stop:
				cancel()
			case <-ctx.Done():
			}
		}()
		a.CheckBackup(ctx, b, true)
	}()
	return true
}

// CheckingBackup is the backup a check runs on; 0 when none runs.
func (a *App) CheckingBackup() int64 { return a.built.checkingID.Load() }

// checkBackupsTick checks, in the background, one backup that was not checked for a week.
func (a *App) checkBackupsTick() {
	if !a.built.checking.CompareAndSwap(false, true) {
		return
	}
	backups, err := a.Store.Backups("")
	if err != nil {
		a.built.checking.Store(false)
		return
	}
	due := a.Clock().Add(-7 * 24 * time.Hour).Unix()
	var next *store.Backup
	for i := range backups {
		b := backups[i]
		if b.Format == 2 && b.Status == "ok" && !b.Damaged && b.CheckedAt < due && (next == nil || b.CheckedAt < next.CheckedAt) {
			next = &backups[i]
		}
	}
	if next == nil {
		a.built.checking.Store(false)
		return
	}
	a.built.checkingID.Store(next.ID)
	a.workers.Add(1)
	go func(b store.Backup) {
		defer a.workers.Done()
		defer a.built.checking.Store(false)
		defer a.built.checkingID.Store(0)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
		defer cancel()
		go func() {
			select {
			case <-a.stop:
				cancel()
			case <-ctx.Done():
			}
		}()
		a.CheckBackup(ctx, b, false)
	}(*next)
}

// builtBackup is the pair of archives of a backup put together for a download or a restore.
type builtBackup struct {
	dir string
	// have names the archives that are in place; only what is asked for is put together.
	have      map[string]bool
	dbSize    int64
	dbSum     string
	filesSize int64
	filesSum  string
	used      time.Time
	users     int
}

type builtCache struct {
	mu    sync.Mutex
	items map[int64]*builtBackup
	// building serialises putting together the archives of one backup.
	building sync.Map
	// checking: a check of backups runs in the background, on the backup checkingID.
	checking   atomic.Bool
	checkingID atomic.Int64
	// progress of the archives being put together, by backup.
	progress sync.Map
}

// BuildProgress is how far the archives of a backup are, in bytes of their contents.
type BuildProgress struct {
	done, total atomic.Int64
}

// errNoRoom: the disk of Lighthouse cannot take the archives.
var errNoRoom = errors.New("disk full")

// ArchiveProgress tells how many bytes of the archives of a backup are put together; false when
// nothing is being put together right now.
func (a *App) ArchiveProgress(id int64) (done, total int64, running bool) {
	p, ok := a.built.progress.Load(id)
	if !ok {
		return 0, 0, false
	}
	bp := p.(*BuildProgress)
	return bp.done.Load(), bp.total.Load(), true
}

// NeedsPreparation reports whether a download of a backup is put together first.
func (a *App) NeedsPreparation(b store.Backup) bool { return b.Format == 2 }

// PrepareArchives puts the archives of a backup together ahead of a download, so that a problem
// can be told before the browser saves a file. archive is one of them or the name of the bundle.
func (a *App) PrepareArchives(b store.Backup, archive string) error {
	need := []string{backupNames.Database, backupNames.Files}
	if archive == backupNames.Database || archive == backupNames.Files {
		need = []string{archive}
	}
	if _, err := a.builtArchives(b, need...); err != nil {
		a.Log.Warn("backup not prepared for download", "backup", b.ID, "err", err)
		switch {
		case errors.Is(err, errNoRoom):
			return Fail(http.StatusInsufficientStorage, "NO_SPACE", "errors.backup_no_room")
		case errors.Is(err, objstore.ErrDamaged), objstore.Missing(err):
			return Fail(http.StatusConflict, "DAMAGED", "errors.backup_damaged")
		}
		return Fail(http.StatusBadGateway, "STORAGE", "errors.backup_not_prepared")
	}
	a.releaseBuilt(b.ID)
	return nil
}

// builtArchives puts the needed archives of a backup together once and keeps them for a while;
// the caller gives them back with releaseBuilt.
func (a *App) builtArchives(b store.Backup, need ...string) (*builtBackup, error) {
	m, _ := a.built.building.LoadOrStore(b.ID, &sync.Mutex{})
	gate := m.(*sync.Mutex)
	gate.Lock()
	defer gate.Unlock()
	a.built.mu.Lock()
	if a.built.items == nil {
		a.built.items = map[int64]*builtBackup{}
	}
	have := a.built.items[b.ID]
	if have != nil {
		for name := range have.have {
			if _, err := os.Stat(filepath.Join(have.dir, name)); err != nil {
				delete(a.built.items, b.ID) // somebody cleared the folder
				have = nil
				break
			}
		}
	}
	missing := need
	if have != nil {
		missing = slices.DeleteFunc(slices.Clone(need), func(name string) bool { return have.have[name] })
		have.users++
		have.used = time.Now()
	}
	a.built.mu.Unlock()
	if len(missing) == 0 {
		return have, nil
	}
	fail := func(err error) (*builtBackup, error) {
		if have != nil {
			a.releaseBuilt(b.ID)
		}
		return nil, err
	}
	if err := os.MkdirAll(a.backupWorkDir(), 0o700); err != nil {
		return fail(err)
	}
	// Room for the archives, with a reserve.
	size := int64(256 << 20)
	for _, name := range missing {
		if name == backupNames.Files {
			size += b.FilesSize
		} else {
			size += b.DBSize
		}
	}
	var disk SystemStatus
	readPlatform(&disk, a.Cfg.DataDir)
	if disk.DiskTotal > 0 && disk.DiskFree < uint64(size) {
		return fail(errNoRoom)
	}
	out := have
	if out == nil {
		dir, err := os.MkdirTemp(a.backupWorkDir(), "built-")
		if err != nil {
			return nil, err
		}
		out = &builtBackup{dir: dir, have: map[string]bool{}, users: 1}
	}
	progress := &BuildProgress{}
	a.built.progress.Store(b.ID, progress)
	defer a.built.progress.Delete(b.ID)
	if err := a.buildArchives(b, out, missing, progress); err != nil {
		if have == nil {
			os.RemoveAll(out.dir)
		}
		for _, name := range missing {
			os.Remove(filepath.Join(out.dir, name))
		}
		return fail(err)
	}
	a.built.mu.Lock()
	for _, name := range missing {
		out.have[name] = true
	}
	out.used = time.Now()
	a.built.items[b.ID] = out
	a.built.mu.Unlock()
	return out, nil
}

func (a *App) releaseBuilt(id int64) {
	a.built.mu.Lock()
	defer a.built.mu.Unlock()
	if have := a.built.items[id]; have != nil {
		have.users--
		have.used = time.Now()
	}
}

// forgetBuilt removes the archives put together for a backup that is gone.
func (a *App) forgetBuilt(id int64) {
	a.built.mu.Lock()
	defer a.built.mu.Unlock()
	if have := a.built.items[id]; have != nil && have.users <= 0 {
		os.RemoveAll(have.dir)
		delete(a.built.items, id)
	}
}

// pruneBuilt removes archives that were not used for a while; at the start everything goes.
func (a *App) pruneBuilt(all bool) {
	a.built.mu.Lock()
	known := map[string]bool{}
	for id, have := range a.built.items {
		if have.users <= 0 && (all || time.Since(have.used) > 20*time.Minute) {
			os.RemoveAll(have.dir)
			delete(a.built.items, id)
			continue
		}
		known[filepath.Base(have.dir)] = true
	}
	a.built.mu.Unlock()
	entries, _ := os.ReadDir(a.backupWorkDir())
	for _, e := range entries {
		info, err := e.Info()
		if err == nil && !known[e.Name()] && (all || time.Since(info.ModTime()) > 13*time.Hour) {
			os.RemoveAll(filepath.Join(a.backupWorkDir(), e.Name()))
		}
	}
}

// storedExtensions are files that are compressed already; they are stored as they are.
var storedExtensions = map[string]bool{"jpg": true, "jpeg": true, "png": true, "gif": true, "webp": true, "avif": true, "zip": true, "gz": true, "bz2": true, "xz": true, "7z": true,
	"rar": true, "mp3": true, "mp4": true, "m4a": true, "m4v": true, "mov": true, "webm": true, "ogg": true, "pdf": true, "woff": true, "woff2": true, "docx": true, "xlsx": true, "pptx": true}

// Write counts what went into the archives.
func (p *BuildProgress) Write(b []byte) (int, error) {
	p.done.Add(int64(len(b)))
	return len(b), nil
}

// statusOf is what a manifest header says, in the form the instructions and the archive manifest take.
func statusOf(h objstore.Header, files int) backupStatus {
	return backupStatus{Tables: h.Tables, Rows: h.Rows, Views: h.Views, Files: files, Site: backupSiteFacts{
		Home: h.Home, SiteURL: h.SiteURL, Prefix: h.Prefix, WP: h.WP, PHP: h.PHP, DB: h.DBInfo, Charset: h.Charset, Collate: h.Collate, Root: h.Root, Tech: h.Tech}}
}

// buildArchives writes the named archives of a backup into the folder of out. Once both are there,
// the instructions and the checksums lie next to them, as with a backup of format 1.
func (a *App) buildArchives(b store.Backup, out *builtBackup, names []string, progress *BuildProgress) error {
	dir := out.dir
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Hour)
	defer cancel()
	go func() {
		select {
		case <-a.stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	key, err := a.keyOf(b)
	if err != nil {
		return err
	}
	h, db, files, err := a.readPoint(ctx, b)
	if err != nil {
		return err
	}
	wantDB, wantFiles := slices.Contains(names, backupNames.Database), slices.Contains(names, backupNames.Files)
	total := int64(0)
	for _, part := range []struct {
		want bool
		list []objstore.Entry
	}{{wantDB, db}, {wantFiles, files}} {
		for _, e := range part.list {
			if part.want {
				total += e.Size
			}
		}
	}
	progress.total.Store(total)
	st := a.poolStore(b.Pool)
	site := store.Site{Name: b.SiteName, URL: b.SiteURL}
	status := statusOf(h, len(files))
	readme := a.backupReadme(site, b, status)
	at := time.Unix(b.CreatedAt, 0)
	copyObject := func(w io.Writer, e objstore.Entry) error {
		rc, err := st.OpenObject(ctx, e.Hash, b.Encrypted, key, e.Size)
		if err != nil {
			return err
		}
		defer rc.Close()
		n, err := io.Copy(io.MultiWriter(w, progress), rc)
		if err == nil {
			err = ctx.Err()
		}
		if err == nil && n != e.Size {
			err = objstore.ErrDamaged
		}
		return err
	}
	write := func(name string, fill func(zw *zip.Writer) error) (int64, string, error) {
		path := filepath.Join(dir, name)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return 0, "", err
		}
		hash := sha256.New()
		counter := &countWriter{w: io.MultiWriter(f, hash)}
		zw := zip.NewWriter(counter)
		err = fill(zw)
		if err == nil {
			err = addReadme(zw, readme, at)
		}
		if err == nil {
			err = writeManifest(zw, site, b, status)
		}
		if cerr := zw.Close(); err == nil {
			err = cerr
		}
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		return counter.n, hex.EncodeToString(hash.Sum(nil)), err
	}
	if wantDB {
		out.dbSize, out.dbSum, err = write(backupNames.Database, func(zw *zip.Writer) error {
			head := &zip.FileHeader{Name: backupNames.Dump, Method: zip.Deflate, Modified: at}
			w, err := zw.CreateHeader(head)
			if err != nil {
				return err
			}
			for _, e := range db {
				if err := copyObject(w, e); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	if wantFiles {
		out.filesSize, out.filesSum, err = write(backupNames.Files, func(zw *zip.Writer) error {
			for _, e := range files {
				head := &zip.FileHeader{Name: e.Name, Method: zip.Deflate, Modified: time.Unix(e.Time, 0)}
				if e.Time <= 0 {
					head.Modified = at
				}
				ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(e.Name), "."))
				if storedExtensions[ext] {
					head.Method = zip.Store
				}
				mode := fs.FileMode(e.Mode).Perm()
				if mode == 0 {
					mode = 0o644
				}
				head.SetMode(mode)
				w, err := zw.CreateHeader(head)
				if err != nil {
					return err
				}
				if err := copyObject(w, e); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	if out.dbSum == "" || out.filesSum == "" {
		return nil
	}
	sums := out.dbSum + "  " + backupNames.Database + "\n" + out.filesSum + "  " + backupNames.Files + "\n"
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(sums), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, lang.T("backup.readme_name", nil)), []byte(readme), 0o600); err != nil {
		return err
	}
	return nil
}

// addReadme adds the instructions for restoring by hand to an archive.
func addReadme(zw *zip.Writer, readme string, at time.Time) error {
	w, err := zw.CreateHeader(&zip.FileHeader{Name: lang.T("backup.readme_name", nil), Method: zip.Deflate, Modified: at})
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, readme)
	return err
}

// builtFile opens one of the archives put together for a backup; closing it gives them back.
func (a *App) builtFile(b store.Backup, archive string) (io.ReadCloser, int64, error) {
	built, err := a.builtArchives(b, archive)
	if err != nil {
		return nil, 0, err
	}
	f, err := os.Open(filepath.Join(built.dir, archive))
	if err != nil {
		a.releaseBuilt(b.ID)
		return nil, 0, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		a.releaseBuilt(b.ID)
		return nil, 0, err
	}
	return &closeBoth{ReadCloser: f, after: func() { a.releaseBuilt(b.ID) }}, info.Size(), nil
}

// ConvertBackups turns the backups that still lie as archives into format 2, one after the other.
func (a *App) ConvertBackups() {
	backups, err := a.Store.Backups("")
	if err != nil {
		return
	}
	for _, b := range backups {
		select {
		case <-a.stop:
			return
		default:
		}
		if b.Format == 2 || b.Status != "ok" {
			continue
		}
		if _, err := a.convertBackup(b, b.Encrypted, b.Secret); err != nil {
			a.Log.Warn("backup not converted", "backup", b.ID, "err", err)
		}
	}
}

// convertBackup takes the archives of a backup of format 1 into its pool, sealed or not, and
// removes them. secret is the sealed password the backup is stored under when it is sealed.
func (a *App) convertBackup(b store.Backup, sealed bool, secret string) (store.Backup, error) {
	pool := poolOf(b.SiteID, filepath.Base(b.Folder))
	lock := a.poolLock(pool)
	lock.Lock()
	defer lock.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Hour)
	defer cancel()
	work, err := os.MkdirTemp(a.backupWorkDir(), "convert-")
	if err != nil {
		if err := os.MkdirAll(a.backupWorkDir(), 0o700); err != nil {
			return b, err
		}
		if work, err = os.MkdirTemp(a.backupWorkDir(), "convert-"); err != nil {
			return b, err
		}
	}
	defer os.RemoveAll(work)
	names := a.BackupNames(b)
	// The archives as plain ZIP files: as they lie, or taken out of the encrypted file.
	plainArchive := func(archive string) (string, error) {
		if !b.Encrypted {
			return a.BackupPath(b, archive), nil
		}
		rc, _, err := a.OpenArchive(b, archive)
		if err != nil {
			return "", err
		}
		defer rc.Close()
		path := filepath.Join(work, archive)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return "", err
		}
		_, err = io.Copy(f, rc)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		return path, err
	}
	in, err := a.newIngest(ctx, pool, sealed)
	if err != nil {
		return b, err
	}
	header := objstore.Header{Name: b.SiteName, URL: b.SiteURL, Created: b.CreatedAt, Tables: b.Tables, Rows: b.Rows,
		Prefix: b.SitePrefix, Home: b.SiteHome, Root: b.SiteRoot, WP: b.SiteWP, LeftOut: b.LeftOut}
	var db, files []objstore.Entry
	dbPath, err := plainArchive(names.Database)
	if err != nil {
		return b, err
	}
	if zr, err := zip.OpenReader(dbPath); err == nil {
		if facts := readManifest(&zr.Reader); facts != nil {
			f := facts.Site
			header.Home, header.SiteURL, header.Prefix, header.WP, header.PHP, header.DBInfo = f.Home, f.SiteURL, f.Prefix, f.WP, f.PHP, f.DB
			header.Charset, header.Collate, header.Root, header.Tech = f.Charset, f.Collate, f.Root, f.Tech
		}
		for _, f := range zr.File {
			if f.Name != names.Dump && f.Name != backupNames.Dump && f.Name != earlierBackupNames.Dump {
				continue
			}
			rc, err := f.Open()
			if err != nil {
				zr.Close()
				return b, err
			}
			pieces, err := in.putDump(rc)
			rc.Close()
			if err != nil {
				zr.Close()
				return b, err
			}
			db = append(db, pieces...)
		}
		zr.Close()
	} else {
		return b, err
	}
	header.DB = len(db) > 0
	filesPath, err := plainArchive(names.Files)
	if err != nil {
		return b, err
	}
	zr, err := zip.OpenReader(filesPath)
	if err != nil {
		return b, err
	}
	readmes := readmeNames()
	seen := map[string]bool{}
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, "/") || f.Name == BackupManifest || slices.Contains(readmes, f.Name) || !archivePath(f.Name) || seen[f.Name] {
			continue
		}
		seen[f.Name] = true
		rc, err := f.Open()
		if err != nil {
			zr.Close()
			return b, err
		}
		hash, size, err := in.put(rc, 0)
		rc.Close()
		if err != nil {
			zr.Close()
			return b, err
		}
		files = append(files, objstore.Entry{Kind: "f", Name: f.Name, Hash: hash, Size: size, Time: f.Modified.Unix(), Mode: uint32(f.Mode().Perm())})
	}
	zr.Close()
	header.Files = len(files) > 0
	folder := filepath.Base(b.Folder)
	if missing := in.confirm(append(slices.Clone(db), files...)); len(missing) > 0 {
		return b, objstore.ErrDamaged
	}
	if err := in.writePoint(folder, header, db, files); err != nil {
		return b, err
	}
	b.Format, b.Pool, b.Encrypted, b.Secret = 2, pool, sealed, secret
	if !sealed {
		b.Secret = ""
	}
	b.DBSize, b.DBSHA256 = sumSizes(db), contentDigest(db, false)
	b.FilesSize, b.FilesSHA256, b.Files = sumSizes(files), contentDigest(files, true), len(files)
	b.NewBytes, b.CheckedAt = in.added, a.Clock().Unix()
	if err := a.Store.StoreBackupObjects(b); err != nil {
		in.st.RemoveManifest(ctx, folder)
		return b, err
	}
	os.RemoveAll(filepath.Join(a.backupDir(), folder))
	a.forgetBuilt(b.ID)
	return b, nil
}

// sealedPassword seals a password with the key of the instance for storing it with a backup.
func (a *App) sealedPassword(password string) (string, error) {
	if password == "" {
		return "", nil
	}
	return a.Keys.Encrypt(password)
}
