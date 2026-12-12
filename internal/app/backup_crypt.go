package app

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yeka/zip"

	"lighthouse/internal/store"
)

// An encrypted backup lies as one file: a ZIP whose two archives and checksums are encrypted
// with AES-256 under the password of the backup; what the backup is of and the instructions
// stay readable. 7-Zip and comparable tools open it with the password.

// passwordAlphabet leaves out letters and digits that are easily mixed up.
const passwordAlphabet = "abcdefghjkmnpqrstuvwxyz23456789"

// MinBackupPassword is the shortest own password a site may get.
const MinBackupPassword = 12

// NewBackupPassword makes a password of six groups of five characters.
func NewBackupPassword() string {
	var parts []string
	for g := 0; g < 6; g++ {
		var b strings.Builder
		for i := 0; i < 5; i++ {
			n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(passwordAlphabet))))
			b.WriteByte(passwordAlphabet[n.Int64()])
		}
		parts = append(parts, b.String())
	}
	return strings.Join(parts, "-")
}

// ErrWrongPassword: the password does not open the backup.
var ErrWrongPassword = errors.New("wrong password")

// BackupSecret gives the password of an encrypted backup.
func (a *App) BackupSecret(b store.Backup) (string, error) {
	if !b.Encrypted || b.Secret == "" {
		return "", errors.New("not encrypted")
	}
	return a.Keys.Decrypt(b.Secret)
}

// bundleEntry is one entry of the one-file backup; only the archives and their checksums are
// encrypted.
type bundleEntry struct {
	name    string
	encrypt bool
}

// bundleEntries are the entries of the one-file backup under the names of the backup. The
// instructions are taken under the name they have.
func bundleEntries(names BackupNames) []bundleEntry {
	entries := []bundleEntry{{BackupManifest, false}}
	for _, readme := range readmeNames() {
		entries = append(entries, bundleEntry{readme, false})
	}
	return append(entries, bundleEntry{"SHA256SUMS", true}, bundleEntry{names.Database, true}, bundleEntry{names.Files, true})
}

// bundleSource opens one entry of a backup for putting it into a bundle.
type bundleSource func(name string) (io.ReadCloser, error)

// writeBundle writes the entries a source gives into one ZIP; with a password the archives and
// the checksums are encrypted. The archives are compressed already and are stored as they are.
func writeBundle(w io.Writer, names BackupNames, open bundleSource, password string, at time.Time) error {
	zw := zip.NewWriter(w)
	for _, e := range bundleEntries(names) {
		name := e.name
		src, err := open(name)
		if err != nil {
			continue
		}
		head := &zip.FileHeader{Name: name, Method: zip.Deflate}
		head.SetModTime(at)
		if strings.HasSuffix(name, ".zip") {
			head.Method = zip.Store
		}
		if e.encrypt && password != "" {
			head.SetPassword(password)
			head.SetEncryptionMethod(zip.AES256Encryption)
		}
		out, err := zw.CreateHeader(head)
		if err == nil {
			_, err = io.Copy(out, src)
		}
		src.Close()
		if err != nil {
			return err
		}
	}
	return zw.Close()
}

// folderSource reads the entries of a backup that lies as separate files.
func (a *App) folderSource(b store.Backup) bundleSource {
	dir := filepath.Join(a.backupDir(), filepath.Base(b.Folder))
	return func(name string) (io.ReadCloser, error) {
		if name == BackupManifest {
			return manifestOf(b), nil
		}
		return os.Open(filepath.Join(dir, name))
	}
}

// manifestOf describes a backup for the one-file download: what it is of, and the checksums of
// its archives, so another instance can place it without opening it.
func manifestOf(b store.Backup) io.ReadCloser {
	m := map[string]any{
		"format": 1, "name": b.SiteName, "url": b.SiteURL, "created_at": b.CreatedAt, "tables": b.Tables, "files": b.Files,
		"site":      map[string]any{"prefix": b.SitePrefix, "home": b.SiteHome, "root": b.SiteRoot, "wp": b.SiteWP},
		"encrypted": b.Encrypted, "db_sha256": b.DBSHA256, "files_sha256": b.FilesSHA256, "db_size": b.DBSize, "files_size": b.FilesSize,
	}
	data, _ := json.MarshalIndent(m, "", "  ")
	return io.NopCloser(strings.NewReader(string(data)))
}

// bundleSourceOf reads the entries of an encrypted backup out of its bundle, decrypted.
func (a *App) bundleSourceOf(b store.Backup, password string) (bundleSource, func(), error) {
	zr, err := zip.OpenReader(a.BackupPath(b, a.BackupNames(b).Bundle))
	if err != nil {
		return nil, nil, err
	}
	open := func(name string) (io.ReadCloser, error) {
		for _, f := range zr.File {
			if f.Name != name {
				continue
			}
			if f.IsEncrypted() {
				f.SetPassword(password)
			}
			return f.Open()
		}
		if name == BackupManifest {
			return manifestOf(b), nil
		}
		return nil, os.ErrNotExist
	}
	return open, func() { zr.Close() }, nil
}

// sealBackup turns a backup into one encrypted file under the password and removes the separate
// archives. The checksum of the file lies next to it.
func (a *App) sealBackup(b store.Backup, password string) (store.Backup, error) {
	names := a.BackupNames(b)
	path := a.BackupPath(b, names.Bundle)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
	if err != nil {
		return b, err
	}
	hash := sha256.New()
	counter := &countWriter{w: io.MultiWriter(f, hash)}
	b.Encrypted = true
	err = writeBundle(counter, names, a.folderSource(b), password, time.Unix(b.CreatedAt, 0))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
		return b, err
	}
	secret, err := a.Keys.Encrypt(password)
	if err != nil {
		os.Remove(path)
		return b, err
	}
	b.Secret, b.BundleSize, b.BundleSHA256 = secret, counter.n, hex.EncodeToString(hash.Sum(nil))
	if err := a.Store.SealBackup(b.ID, b.Secret, b.BundleSize, b.BundleSHA256); err != nil {
		os.Remove(path)
		return b, err
	}
	dir := filepath.Dir(path)
	os.Remove(filepath.Join(dir, names.Database))
	os.Remove(filepath.Join(dir, names.Files))
	os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(b.BundleSHA256+"  "+names.Bundle+"\n"), 0o640)
	return b, nil
}

type countWriter struct {
	w io.Writer
	n int64
}

func (c *countWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// CheckBackupPassword tells whether a password is the one of an encrypted backup for the user.
func (a *App) CheckBackupPassword(b store.Backup, password string) bool {
	want, err := a.backupPasswordOf(b)
	return err == nil && password != "" && subtle.ConstantTimeCompare([]byte(password), []byte(want)) == 1
}

// SendBundle writes the one-file download of a backup: an encrypted backup under the password
// its site has now (as it lies, when that is the one it was stored under), or decrypted when
// asked; a backup that lies unencrypted is put together as it is sent.
func (a *App) SendBundle(w io.Writer, b store.Backup, decrypted bool) error {
	names := a.BackupNames(b)
	if !b.Encrypted {
		return writeBundle(w, names, a.folderSource(b), "", time.Unix(b.CreatedAt, 0))
	}
	stored, err := a.BackupSecret(b)
	if err != nil {
		return err
	}
	want := ""
	if !decrypted {
		if want, err = a.backupPasswordOf(b); err != nil {
			return err
		}
		if want == stored {
			f, err := os.Open(a.BackupPath(b, names.Bundle))
			if err != nil {
				return err
			}
			defer f.Close()
			_, err = io.Copy(w, f)
			return err
		}
	}
	open, done, err := a.bundleSourceOf(b, stored)
	if err != nil {
		return err
	}
	defer done()
	facts := b
	facts.Encrypted = want != ""
	return writeBundle(w, names, func(name string) (io.ReadCloser, error) {
		if name == BackupManifest {
			return manifestOf(facts), nil
		}
		return open(name)
	}, want, time.Unix(b.CreatedAt, 0))
}

// OpenArchive opens one archive of a backup for reading from the start, decrypted if the backup
// is encrypted, with its size.
func (a *App) OpenArchive(b store.Backup, archive string) (io.ReadCloser, int64, error) {
	size := b.DBSize
	if archive == a.BackupNames(b).Files {
		size = b.FilesSize
	}
	if !b.Encrypted {
		f, err := os.Open(a.BackupPath(b, archive))
		if err != nil {
			return nil, 0, err
		}
		info, err := f.Stat()
		if err != nil {
			f.Close()
			return nil, 0, err
		}
		return f, info.Size(), nil
	}
	password, err := a.BackupSecret(b)
	if err != nil {
		return nil, 0, err
	}
	open, done, err := a.bundleSourceOf(b, password)
	if err != nil {
		return nil, 0, err
	}
	rc, err := open(archive)
	if err != nil {
		done()
		return nil, 0, err
	}
	return &closeBoth{ReadCloser: rc, after: done}, size, nil
}

type closeBoth struct {
	io.ReadCloser
	after func()
}

func (c *closeBoth) Close() error {
	err := c.ReadCloser.Close()
	c.after()
	return err
}

// archivePresent tells whether the archives of a backup are here.
func (a *App) archivePresent(b store.Backup, archive string) bool {
	name := archive
	if b.Encrypted {
		name = a.BackupNames(b).Bundle
	}
	_, err := os.Stat(a.BackupPath(b, name))
	return err == nil
}
