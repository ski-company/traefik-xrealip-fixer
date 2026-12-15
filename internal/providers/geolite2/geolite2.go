// Package geolite2 downloads MaxMind GeoLite2 Country databases.
package geolite2

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	CountryEditionID   = "GeoLite2-Country"
	DefaultDownloadURL = "https://download.maxmind.com/app/geoip_download"
	maxDatabaseBytes   = 128 << 20
	maxArchiveBytes    = 128 << 20
	maxExpandedBytes   = 160 << 20
	// https://dev.maxmind.com/geoip/updating-databases/
	maxMindStorage = "mm-prod-geoip-databases.a2649acb697e2c09b632799562c076f2.r2.cloudflarestorage.com"
)

var httpClient = &http.Client{Timeout: 2 * time.Minute, CheckRedirect: checkRedirect}

func validEndpoint(u *url.URL) bool {
	return u != nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

func ValidateEndpoint(endpoint string) error {
	if endpoint == "" {
		return nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || !validEndpoint(u) {
		return errors.New("geoLite2DownloadURL must be HTTPS without credentials or fragment")
	}
	return nil
}

// Allow same-origin redirects and MaxMind's signed storage URL only.
// The original URL contains the license key and must never be a Referer.
func checkRedirect(req *http.Request, via []*http.Request) error {
	req.Header.Del("Referer")
	if len(via) == 0 || len(via) > 4 || !validEndpoint(req.URL) {
		return errors.New("invalid GeoLite2 redirect")
	}
	from := via[len(via)-1].URL.Host
	to := req.URL.Host
	if strings.EqualFold(from, to) {
		return nil
	}
	if strings.EqualFold(from, "download.maxmind.com") && strings.EqualFold(to, maxMindStorage) && !req.URL.Query().Has("license_key") {
		return nil
	}
	return errors.New("unexpected GeoLite2 redirect destination")
}

// Config contains the MaxMind download settings.
type Config struct {
	LicenseKey  string
	DownloadURL string
}

// RateLimitError carries only the delay, never the request URL or license key.
type RateLimitError struct{ RetryAfter time.Duration }

func (e *RateLimitError) Error() string { return "GeoLite2 rate limited (HTTP 429)" }

func retryAfter(raw string, now time.Time) time.Duration {
	raw = strings.TrimSpace(raw)
	if seconds, err := strconv.ParseUint(raw, 10, 64); err == nil && seconds > 0 && seconds <= uint64((1<<63-1)/time.Second) {
		return time.Duration(seconds) * time.Second
	}
	if date, err := http.ParseTime(raw); err == nil && date.After(now) {
		return date.Sub(now)
	}
	return time.Hour
}

func request(ctx context.Context, method, endpoint string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, nil)
	if err != nil {
		return nil, errors.New("invalid GeoLite2 download request")
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, errors.New("GeoLite2 request failed")
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		_ = resp.Body.Close()
		return nil, &RateLimitError{RetryAfter: retryAfter(resp.Header.Get("Retry-After"), time.Now())}
	}
	return resp, nil
}

// DownloadCountryDatabase returns nil data when the published database is current.
func DownloadCountryDatabase(ctx context.Context, cfg Config, current time.Time) ([]byte, time.Time, error) {
	if cfg.LicenseKey == "" {
		return nil, current, errors.New("MaxMind GeoLite2 license key is required")
	}
	endpoint, err := countryDownloadURL(cfg.DownloadURL, cfg.LicenseKey)
	if err != nil {
		return nil, current, err
	}

	if !current.IsZero() {
		head, err := request(ctx, http.MethodHead, endpoint)
		if err != nil {
			return nil, current, err
		}
		_ = head.Body.Close()
		switch head.StatusCode {
		case http.StatusOK:
			modified, err := http.ParseTime(head.Header.Get("Last-Modified"))
			if err == nil && !modified.After(current) {
				return nil, current, nil
			}
		case http.StatusMethodNotAllowed, http.StatusNotImplemented:
			// Mirrors without HEAD support still work through GET.
		default:
			return nil, current, fmt.Errorf("GeoLite2 HEAD: unexpected status %d", head.StatusCode)
		}
	}

	resp, err := request(ctx, http.MethodGet, endpoint)
	if err != nil {
		return nil, current, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, current, fmt.Errorf("GeoLite2 GET: unexpected status %d", resp.StatusCode)
	}
	if resp.ContentLength > maxArchiveBytes {
		return nil, current, errors.New("GeoLite2 archive too large")
	}
	data, err := ExtractCountryDatabase(resp.Body)
	if err != nil {
		return nil, current, errors.New("invalid or oversized GeoLite2 archive")
	}
	// Only the GET response describes the bytes we actually received.
	modified, _ := http.ParseTime(resp.Header.Get("Last-Modified"))
	return data, modified, nil
}

// ExtractCountryDatabase returns the first MMDB file found in a MaxMind tar.gz archive.
func ExtractCountryDatabase(r io.Reader) ([]byte, error) {
	return extractArchive(r, maxArchiveBytes, maxExpandedBytes)
}

func extractArchive(r io.Reader, compressedLimit, expandedLimit int64) ([]byte, error) {
	compressed := &io.LimitedReader{R: r, N: compressedLimit + 1}
	gz, err := gzip.NewReader(compressed)
	if err != nil {
		return nil, fmt.Errorf("open GeoLite2 archive: %w", err)
	}
	defer func() { _ = gz.Close() }()

	expanded := &io.LimitedReader{R: gz, N: expandedLimit + 1}
	tr := tar.NewReader(expanded)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read GeoLite2 archive: %w", err)
		}
		if header == nil || header.Typeflag != tar.TypeReg {
			continue
		}
		if !strings.HasSuffix(strings.ToLower(header.Name), ".mmdb") {
			continue
		}

		if header.Size <= 0 || header.Size > maxDatabaseBytes || header.Size >= expanded.N {
			return nil, errors.New("invalid GeoLite2 database size")
		}
		data := make([]byte, int(header.Size))
		if _, err := io.ReadFull(tr, data); err != nil {
			return nil, errors.New("truncated GeoLite2 database")
		}
		// Check gzip integrity and the total size, including unrelated TAR entries.
		if _, err := io.Copy(io.Discard, expanded); err != nil || expanded.N == 0 || compressed.N == 0 {
			return nil, errors.New("invalid or oversized GeoLite2 archive")
		}
		return data, nil
	}

	return nil, errors.New("GeoLite2 Country database not found in archive")
}

func countryDownloadURL(endpoint string, licenseKey string) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil || !validEndpoint(u) {
		return "", errors.New("invalid GeoLite2 HTTPS endpoint")
	}

	q := u.Query()
	q.Set("edition_id", CountryEditionID)
	q.Set("license_key", licenseKey)
	q.Set("suffix", "tar.gz")
	u.RawQuery = q.Encode()

	return u.String(), nil
}
