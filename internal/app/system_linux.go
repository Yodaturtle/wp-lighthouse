package app

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// readPlatform reads load, memory and disk from /proc, the cgroup files and statfs.
func readPlatform(st *SystemStatus, dataDir string) {
	if raw, err := os.ReadFile("/proc/loadavg"); err == nil {
		for _, f := range strings.Fields(string(raw))[:3] {
			if v, err := strconv.ParseFloat(f, 64); err == nil {
				st.Load = append(st.Load, v)
			}
		}
	}
	if f, err := os.Open("/proc/meminfo"); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			fields := strings.Fields(sc.Text())
			if len(fields) < 2 {
				continue
			}
			v, _ := strconv.ParseUint(fields[1], 10, 64)
			switch fields[0] {
			case "MemTotal:":
				st.MemTotal = v * 1024
			case "MemAvailable:":
				st.MemAvailable = v * 1024
			}
		}
		f.Close()
	}
	if raw, err := os.ReadFile("/sys/fs/cgroup/memory.max"); err == nil {
		if v, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64); err == nil {
			st.MemLimit = v
		}
	}
	if raw, err := os.ReadFile("/sys/fs/cgroup/memory.current"); err == nil {
		st.MemCgroup, _ = strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64)
	}
	if f, err := os.Open("/proc/self/status"); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			if fields := strings.Fields(sc.Text()); len(fields) >= 2 && fields[0] == "VmRSS:" {
				v, _ := strconv.ParseUint(fields[1], 10, 64)
				st.AppRSS = v * 1024
			}
		}
		f.Close()
	}
	var fsst syscall.Statfs_t
	if err := syscall.Statfs(dataDir, &fsst); err == nil {
		st.DiskTotal = fsst.Blocks * uint64(fsst.Bsize)
		st.DiskFree = fsst.Bavail * uint64(fsst.Bsize)
	}
}
