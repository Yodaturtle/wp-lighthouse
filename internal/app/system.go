package app

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// SystemStatus describes the machine and the use of resources by Lighthouse.
type SystemStatus struct {
	Version   string `json:"version"`
	GoVersion string `json:"go_version"`
	StartedAt int64  `json:"started_at"`
	CPUs      int    `json:"cpus"`
	// Load is the load average over 1, 5 and 15 minutes (empty where not available).
	Load []float64 `json:"load"`
	// Host memory, and the limit of the container where one is set.
	MemTotal     uint64 `json:"mem_total"`
	MemAvailable uint64 `json:"mem_available"`
	MemLimit     uint64 `json:"mem_limit"`
	MemCgroup    uint64 `json:"mem_cgroup"`
	// Memory of Lighthouse itself.
	AppRSS     uint64 `json:"app_rss"`
	AppHeap    uint64 `json:"app_heap"`
	Goroutines int    `json:"goroutines"`
	// Disk of the data directory.
	DiskTotal uint64 `json:"disk_total"`
	DiskFree  uint64 `json:"disk_free"`
	// Data of Lighthouse.
	DatabaseSize int64 `json:"database_size"`
	PackagesSize int64 `json:"packages_size"`
	DocsSize     int64 `json:"docs_size"`
	// Backups of the sites: the space their folder takes and how many are complete.
	BackupsSize int64 `json:"backups_size"`
	Backups     int   `json:"backups"`
	Sites       int   `json:"sites"`
	Plugins     int   `json:"plugins"`
	Versions    int   `json:"versions"`
}

var startedAt = time.Now()

// System gathers the system status. Values that the platform does not offer stay zero.
func (a *App) System() SystemStatus {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	st := SystemStatus{
		Version: a.Version, GoVersion: runtime.Version(), StartedAt: startedAt.Unix(), CPUs: runtime.NumCPU(),
		AppHeap: ms.HeapAlloc, Goroutines: runtime.NumGoroutine(), Load: []float64{},
	}
	readPlatform(&st, a.Cfg.DataDir)
	for _, name := range []string{"lighthouse.db", "lighthouse.db-wal", "lighthouse.db-shm"} {
		if fi, err := os.Stat(filepath.Join(a.Cfg.DataDir, name)); err == nil {
			st.DatabaseSize += fi.Size()
		}
	}
	st.PackagesSize = dirSize(filepath.Join(a.Cfg.DataDir, "packages"))
	st.DocsSize = dirSize(filepath.Join(a.Cfg.DataDir, "docs"))
	st.BackupsSize = dirSize(a.backupDir()) + dirSize(a.poolsDir())
	if backups, err := a.Store.Backups(""); err == nil {
		for _, b := range backups {
			if b.Status == "ok" {
				st.Backups++
			}
		}
	}
	if sites, err := a.Store.Sites(); err == nil {
		st.Sites = len(sites)
	}
	if plugins, err := a.Store.Plugins(); err == nil {
		st.Plugins = len(plugins)
	}
	if versions, err := a.Store.AllVersions(); err == nil {
		st.Versions = len(versions)
	}
	return st
}

func dirSize(root string) int64 {
	var total int64
	filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if fi, err := d.Info(); err == nil {
				total += fi.Size()
			}
		}
		return nil
	})
	return total
}
