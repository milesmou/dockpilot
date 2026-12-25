package backup

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"dockpilot/internal/store"
)

// S3Client is a zero-dependency AWS Signature Version 4 client compatible with
// Alibaba Cloud OSS (virtual-hosted style), Cloudflare R2, AWS S3, Tencent COS, and MinIO.
type S3Client struct {
	cfg  store.BackupConfig
	http *http.Client
}

func NewS3Client(cfg store.BackupConfig) *S3Client {
	return &S3Client{
		cfg:  cfg,
		http: &http.Client{Timeout: 5 * time.Minute},
	}
}

func (c *S3Client) Configured() bool {
	return strings.TrimSpace(c.cfg.S3Endpoint) != "" &&
		strings.TrimSpace(c.cfg.S3Bucket) != "" &&
		strings.TrimSpace(c.cfg.S3AccessKey) != "" &&
		strings.TrimSpace(c.cfg.S3SecretKey) != ""
}

func (c *S3Client) buildObjectURL(objectKey string) (rawURL, host, canonicalURI string, err error) {
	ep := strings.TrimSpace(c.cfg.S3Endpoint)
	if !strings.HasPrefix(ep, "http://") && !strings.HasPrefix(ep, "https://") {
		ep = "https://" + ep
	}
	u, err := url.Parse(ep)
	if err != nil {
		return "", "", "", fmt.Errorf("invalid s3 endpoint %q: %w", ep, err)
	}

	bucket := strings.TrimSpace(c.cfg.S3Bucket)
	key := strings.TrimLeft(strings.TrimSpace(objectKey), "/")
	encodedKey := encodeS3Path(key)

	usePathStyle := c.shouldUsePathStyle(u.Hostname())
	if usePathStyle {
		host = u.Host
		if encodedKey == "" {
			canonicalURI = "/" + encodeSegment(bucket)
		} else {
			canonicalURI = "/" + encodeSegment(bucket) + "/" + encodedKey
		}
		rawURL = u.Scheme + "://" + host + canonicalURI
		return rawURL, host, canonicalURI, nil
	}

	// Virtual-hosted style (mandatory for Alibaba Cloud OSS, standard for AWS S3)
	host = bucket + "." + u.Host
	if encodedKey == "" {
		canonicalURI = "/"
	} else {
		canonicalURI = "/" + encodedKey
	}
	rawURL = u.Scheme + "://" + host + canonicalURI
	return rawURL, host, canonicalURI, nil
}

func (c *S3Client) shouldUsePathStyle(hostname string) bool {
	lower := strings.ToLower(hostname)
	// Aliyun OSS strictly requires virtual-hosted style unless user is hitting localhost/IP
	if strings.Contains(lower, "aliyuncs.com") {
		return false
	}
	if c.cfg.S3PathStyle {
		return true
	}
	if lower == "localhost" || net.ParseIP(lower) != nil || strings.Contains(lower, "r2.cloudflarestorage.com") {
		return true
	}
	return false
}

func (c *S3Client) PutObject(ctx context.Context, objectKey string, data []byte, contentType string) error {
	if !c.Configured() {
		return fmt.Errorf("S3/OSS/R2 backup storage is not configured")
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	req, err := c.newSignedRequest(ctx, http.MethodPut, objectKey, data, contentType)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("S3 PutObject HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func (c *S3Client) DeleteObject(ctx context.Context, objectKey string) error {
	if !c.Configured() {
		return nil
	}
	req, err := c.newSignedRequest(ctx, http.MethodDelete, objectKey, nil, "")
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("S3 DeleteObject HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

// TestConnection verifies credentials and bucket write/delete access by writing & cleaning a tiny probe file.
func (c *S3Client) TestConnection(ctx context.Context) error {
	if !c.Configured() {
		return fmt.Errorf("please configure endpoint, bucket, access_key, and secret_key first")
	}
	prefix := strings.Trim(strings.TrimSpace(c.cfg.S3Prefix), "/")
	probeKey := ".dockpilot-probe.txt"
	if prefix != "" {
		probeKey = prefix + "/" + probeKey
	}
	if err := c.PutObject(ctx, probeKey, []byte("dockpilot-s3-ok "+time.Now().UTC().Format(time.RFC3339)), "text/plain"); err != nil {
		return err
	}
	_ = c.DeleteObject(ctx, probeKey)
	return nil
}

func (c *S3Client) newSignedRequest(ctx context.Context, method, objectKey string, payload []byte, contentType string) (*http.Request, error) {
	rawURL, host, canonicalURI, err := c.buildObjectURL(objectKey)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	region := strings.TrimSpace(c.cfg.S3Region)
	if region == "" {
		region = "auto"
	}

	payloadHash := sha256Hex(payload)
	var bodyReader io.Reader
	if len(payload) > 0 {
		bodyReader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, bodyReader)
	if err != nil {
		return nil, err
	}
	req.Host = host
	req.ContentLength = int64(len(payload))
	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-content-sha256", payloadHash)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	canonicalHeaders := fmt.Sprintf("host:%s\nx-amz-content-sha256:%s\nx-amz-date:%s\n", host, payloadHash, amzDate)
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	canonicalRequest := strings.Join([]string{
		method,
		canonicalURI,
		"", // canonical query string
		canonicalHeaders,
		signedHeaders,
		payloadHash,
	}, "\n")

	credentialScope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, region)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		credentialScope,
		sha256Hex([]byte(canonicalRequest)),
	}, "\n")

	signingKey := deriveSigningKey(c.cfg.S3SecretKey, dateStamp, region, "s3")
	signature := hex.EncodeToString(hmacSHA256(signingKey, stringToSign))
	authHeader := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		c.cfg.S3AccessKey, credentialScope, signedHeaders, signature)
	req.Header.Set("Authorization", authHeader)
	return req, nil
}

func deriveSigningKey(secret, dateStamp, region, service string) []byte {
	kDate := hmacSHA256([]byte("AWS4"+secret), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, service)
	return hmacSHA256(kService, "aws4_request")
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(data))
	return mac.Sum(nil)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func encodeS3Path(key string) string {
	if key == "" {
		return ""
	}
	parts := strings.Split(key, "/")
	for i, p := range parts {
		parts[i] = encodeSegment(p)
	}
	return strings.Join(parts, "/")
}

func encodeSegment(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
