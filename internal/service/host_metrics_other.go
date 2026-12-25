//go:build !linux

package service

import goruntime "runtime"

func fillPlatformMetrics(m *HostMetrics, _ string) {
	// Lightweight non-Linux fallback for local Windows/macOS development.
	var ms goruntime.MemStats
	goruntime.ReadMemStats(&ms)
	m.MemTotalMB = 4096
	m.MemUsedMB = max(ms.Sys/(1024*1024), 48)
	m.MemUsedPct = float64(m.MemUsedMB) / float64(m.MemTotalMB) * 100
	m.DiskTotalGB = 80
	m.DiskUsedGB = 22.4
	m.DiskUsedPct = 28.0
	m.Load1m = 0.25
}
