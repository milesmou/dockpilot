//go:build linux

package service

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"syscall"
)

func fillPlatformMetrics(m *HostMetrics, dataDir string) {
	// Parse /proc/loadavg
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		fields := strings.Fields(string(b))
		if len(fields) > 0 {
			m.Load1m, _ = strconv.ParseFloat(fields[0], 64)
		}
	}

	// Parse /proc/meminfo
	if f, err := os.Open("/proc/meminfo"); err == nil {
		defer f.Close()
		var totalKB, availKB uint64
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			fields := strings.Fields(sc.Text())
			if len(fields) < 2 {
				continue
			}
			val, _ := strconv.ParseUint(fields[1], 10, 64)
			switch fields[0] {
			case "MemTotal:":
				totalKB = val
			case "MemAvailable:":
				availKB = val
			}
		}
		if totalKB > 0 {
			usedKB := totalKB - availKB
			m.MemTotalMB = totalKB / 1024
			m.MemUsedMB = usedKB / 1024
			m.MemUsedPct = float64(usedKB) / float64(totalKB) * 100
		}
	}

	// Disk usage via Statfs
	var st syscall.Statfs_t
	target := dataDir
	if target == "" {
		target = "/"
	}
	if err := syscall.Statfs(target, &st); err == nil && st.Blocks > 0 {
		total := float64(st.Blocks) * float64(st.Bsize)
		avail := float64(st.Bavail) * float64(st.Bsize)
		used := total - avail
		const gb = 1024 * 1024 * 1024
		m.DiskTotalGB = total / gb
		m.DiskUsedGB = used / gb
		m.DiskUsedPct = used / total * 100
	}
}
