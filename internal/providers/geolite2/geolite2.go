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

// DownloadCountryDatabase fetches and extracts the GeoLite2 Country MMDB.
func DownloadCountryDatabase(ctx context.Context, cfg Config) ([]byte, error) {
	licenseKey := strings.TrimSpace(cfg.LicenseKey)
	if licenseKey == "" {
		return nil, errors.New("MaxMind GeoLite2 license key is required")
	}

	endpoint := strings.TrimSpace(cfg.DownloadURL)
	if endpoint == "" {
		endpoint = DefaultDownloadURL
	}

	downloadURL, err := countryDownloadURL(endpoint, licenseKey)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return nil, errors.New("invalid GeoLite2 download request")
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, errors.New("GeoLite2 download failed")
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download GeoLite2 Country: unexpected status %d", resp.StatusCode)
	}

	if resp.ContentLength > maxArchiveBytes {
		return nil, errors.New("GeoLite2 archive too large")
	}
	data, err := ExtractCountryDatabase(resp.Body)
	if err != nil {
		return nil, errors.New("invalid or oversized GeoLite2 archive")
	}
	return data, nil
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
