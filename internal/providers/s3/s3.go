// Package s3 implements the two conditional object operations used by GeoLite2.
package s3

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

const (
	State    = "traefik/refresh.json"
	Database = "traefik/GeoLite2-Country.mmdb"
)

type Config struct {
	bucket, region, access, secret string
}

var bucketName = regexp.MustCompile("^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$")
var regionName = regexp.MustCompile("^[a-z]{2}-[a-z0-9-]+-[0-9]+$")

func FromEnv() (Config, error) {
	c := Config{
		bucket: os.Getenv("XREALIP_S3_BUCKET"),
		region: os.Getenv("XREALIP_S3_REGION"),
		access: os.Getenv("XREALIP_AWS_ACCESS_KEY_ID"),
		secret: os.Getenv("XREALIP_AWS_SECRET_ACCESS_KEY"),
	}
	if !bucketName.MatchString(c.bucket) || !regionName.MatchString(c.region) || c.access == "" || c.secret == "" || strings.ContainsAny(c.access+c.secret, " \t\r\n") {
		return Config{}, errors.New("missing or invalid XREALIP S3 settings")
	}
	return c, nil
}

func (c Config) Enabled() bool { return c.bucket != "" }

var client = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func mac(key []byte, s string) []byte {
	h := hmac.New(sha256.New, key)
	_, _ = h.Write([]byte(s))
	return h.Sum(nil)
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// SigV4 for fixed ASCII object keys, no query parameters or redirects.
func (c Config) sign(r *http.Request, body []byte, now time.Time) {
	stamp := now.UTC().Format("20060102T150405Z")
	day := stamp[:8]
	scope := day + "/" + c.region + "/s3/aws4_request"
	hash := digest(body)
	r.Header.Set("X-Amz-Date", stamp)
	r.Header.Set("X-Amz-Content-Sha256", hash)
	names := "host"
	headers := "host:" + r.URL.Host + "\n"
	for _, key := range []string{"if-match", "if-none-match", "x-amz-content-sha256", "x-amz-date"} {
		if value := r.Header.Get(key); value != "" {
			names += ";" + key
			headers += key + ":" + value + "\n"
		}
	}
	canonical := r.Method + "\n" + r.URL.Path + "\n\n" + headers + "\n" + names + "\n" + hash
	toSign := "AWS4-HMAC-SHA256\n" + stamp + "\n" + scope + "\n" + digest([]byte(canonical))
	key := mac([]byte("AWS4"+c.secret), day)
	for _, part := range []string{c.region, "s3", "aws4_request"} {
		key = mac(key, part)
	}
	signature := hex.EncodeToString(mac(key, toSign))
	r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+c.access+"/"+scope+", SignedHeaders="+names+", Signature="+signature)
}

func (c Config) request(ctx context.Context, key, etag string, body []byte) (*http.Response, error) {
	method := http.MethodGet
	if body != nil {
		method = http.MethodPut
	}
	url := "https://" + c.bucket + ".s3." + c.region + ".amazonaws.com/" + key
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("invalid S3 request")
	}
	if body != nil && etag == "" {
		req.Header.Set("If-None-Match", "*")
	} else if body != nil {
		req.Header.Set("If-Match", etag)
	} else if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	c.sign(req, body, time.Now())
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("S3 request failed")
	}
	return resp, nil
}

// Get returns no body for a missing object (empty tag) or an unchanged one.
func (c Config) Get(ctx context.Context, key, etag string, limit int64) ([]byte, string, error) {
	resp, err := c.request(ctx, key, etag, nil)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusNotFound:
		return nil, "", nil
	case http.StatusNotModified:
		return nil, etag, nil
	case http.StatusOK:
	default:
		return nil, "", fmt.Errorf("S3 GET %s: HTTP %d", key, resp.StatusCode)
	}
	tag := resp.Header.Get("ETag")
	if tag == "" || resp.ContentLength > limit {
		return nil, "", errors.New("invalid S3 object headers")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) == 0 || int64(len(data)) > limit {
		return nil, "", errors.New("invalid S3 object body")
	}
	return data, tag, nil
}

// Put creates a missing object or replaces the exact version we read.
func (c Config) Put(ctx context.Context, key, etag string, data []byte) (string, error) {
	resp, err := c.request(ctx, key, etag, data)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	tag := resp.Header.Get("ETag")
	if resp.StatusCode != http.StatusOK || tag == "" {
		return "", fmt.Errorf("S3 PUT %s: HTTP %d", key, resp.StatusCode)
	}
	return tag, nil
}
