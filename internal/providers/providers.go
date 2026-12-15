package providers

import (
	"fmt"
	"io"
	"net/http"
	"time"
)

type Provider string

const (
	Unknown    Provider = "unknown"
	Direct     Provider = "direct"
	Cloudfront Provider = "cloudfront"
	Cloudflare Provider = "cloudflare"
)

var cdnClient = &http.Client{Timeout: 10 * time.Second}

// Download reads a bounded CDN response. GeoLite2 has its own redirect policy.
func Download(url string, limit int64) ([]byte, error) {
	resp, err := cdnClient.Get(url)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("CDN list exceeds %d bytes", limit)
	}
	return body, nil
}
