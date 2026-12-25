package service

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"os"
	"runtime"
	"strings"
	"time"
)

type HostMetrics struct {
	Hostname      string  `json:"hostname"`
	OS            string  `json:"os"`
	Arch          string  `json:"arch"`
	NumCPU        int     `json:"num_cpu"`
	Load1m        float64 `json:"load_1m"`
	MemTotalMB    uint64  `json:"mem_total_mb"`
	MemUsedMB     uint64  `json:"mem_used_mb"`
	MemUsedPct    float64 `json:"mem_used_pct"`
	DiskTotalGB   float64 `json:"disk_total_gb"`
	DiskUsedGB    float64 `json:"disk_used_gb"`
	DiskUsedPct   float64 `json:"disk_used_pct"`
	RuntimeMode   string  `json:"runtime_mode"`
	CollectedAt   string  `json:"collected_at"`
}

type TLSCertStatus struct {
	Domain        string `json:"domain"`
	Valid         bool   `json:"valid"`
	Issuer        string `json:"issuer,omitempty"`
	NotAfter      string `json:"not_after,omitempty"`
	DaysRemaining int    `json:"days_remaining"`
	Error         string `json:"error,omitempty"`
}

func CollectHostMetrics(dataDir, runtimeMode string) HostMetrics {
	hostname, _ := os.Hostname()
	m := HostMetrics{
		Hostname:    hostname,
		OS:          runtime.GOOS,
		Arch:        runtime.GOARCH,
		NumCPU:      runtime.NumCPU(),
		RuntimeMode: runtimeMode,
		CollectedAt: time.Now().UTC().Format(time.RFC3339),
	}
	fillPlatformMetrics(&m, dataDir)
	return m
}

// CheckTLSCert inspects the live TLS certificate of a domain on port 443.
// In mock runtime mode, it returns a realistic simulated Let's Encrypt certificate.
func CheckTLSCert(ctx context.Context, domain, runtimeMode string) TLSCertStatus {
	domain = strings.TrimSpace(domain)
	if domain == "" {
		return TLSCertStatus{Valid: false, Error: "no domain configured"}
	}
	if runtimeMode == "mock" {
		days := 74
		if strings.Contains(strings.ToLower(domain), "expiring") {
			days = 6
		}
		exp := time.Now().UTC().Add(time.Duration(days) * 24 * time.Hour)
		return TLSCertStatus{
			Domain:        domain,
			Valid:         true,
			Issuer:        "Let's Encrypt (mock)",
			NotAfter:      exp.Format(time.RFC3339),
			DaysRemaining: days,
		}
	}

	dialer := &net.Dialer{Timeout: 4 * time.Second}
	conn, err := tls.DialWithDialer(dialer, "tcp", net.JoinHostPort(domain, "443"), &tls.Config{
		ServerName: domain,
	})
	if err != nil {
		return TLSCertStatus{
			Domain: domain,
			Valid:  false,
			Error:  fmt.Sprintf("tls dial failed: %v", err),
		}
	}
	defer conn.Close()

	certs := conn.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return TLSCertStatus{Domain: domain, Valid: false, Error: "no peer certificate returned"}
	}
	leaf := certs[0]
	days := int(time.Until(leaf.NotAfter).Hours() / 24)
	return TLSCertStatus{
		Domain:        domain,
		Valid:         time.Now().Before(leaf.NotAfter),
		Issuer:        leaf.Issuer.CommonName,
		NotAfter:      leaf.NotAfter.UTC().Format(time.RFC3339),
		DaysRemaining: days,
	}
}
