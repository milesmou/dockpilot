package backup

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"dockpilot/internal/store"
)

func TestS3ClientSigV4PutAndAliyunVirtualHost(t *testing.T) {
	// Verify virtual-hosted URL construction for Aliyun OSS
	ossClient := NewS3Client(store.BackupConfig{
		S3Endpoint:  "https://oss-cn-hangzhou.aliyuncs.com",
		S3Bucket:    "my-backups",
		S3Region:    "cn-hangzhou",
		S3AccessKey: "ak",
		S3SecretKey: "sk",
	})
	rawURL, host, uri, err := ossClient.buildObjectURL("dockpilot/sys.tar.gz")
	if err != nil {
		t.Fatalf("buildObjectURL oss: %v", err)
	}
	if host != "my-backups.oss-cn-hangzhou.aliyuncs.com" || uri != "/dockpilot/sys.tar.gz" || rawURL != "https://my-backups.oss-cn-hangzhou.aliyuncs.com/dockpilot/sys.tar.gz" {
		t.Fatalf("unexpected OSS virtual-host URL: raw=%s host=%s uri=%s", rawURL, host, uri)
	}

	// Verify live SigV4 signed PutObject & DeleteObject against test server (path style)
	var gotAuth, gotBody, gotPath string
	var deleted bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPut:
			gotAuth = r.Header.Get("Authorization")
			gotPath = r.URL.Path
			b, _ := io.ReadAll(r.Body)
			gotBody = string(b)
			w.WriteHeader(http.StatusOK)
		case http.MethodDelete:
			deleted = true
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()

	c := NewS3Client(store.BackupConfig{
		S3Endpoint:  srv.URL,
		S3Bucket:    "dp-bucket",
		S3Region:    "auto",
		S3AccessKey: "AKIA_TEST",
		S3SecretKey: "SECRET_TEST",
		S3PathStyle: true,
		S3Prefix:    "backups",
	})
	if err := c.TestConnection(context.Background()); err != nil {
		t.Fatalf("TestConnection failed: %v", err)
	}
	if !strings.HasPrefix(gotAuth, "AWS4-HMAC-SHA256 Credential=AKIA_TEST/") {
		t.Fatalf("expected SigV4 auth header, got %q", gotAuth)
	}
	if gotPath != "/dp-bucket/backups/.dockpilot-probe.txt" || !strings.HasPrefix(gotBody, "dockpilot-s3-ok") || !deleted {
		t.Fatalf("unexpected S3 probe: path=%s body=%s deleted=%v", gotPath, gotBody, deleted)
	}
}
