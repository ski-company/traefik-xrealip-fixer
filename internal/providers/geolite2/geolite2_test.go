package geolite2

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestExtractCountryDatabase(t *testing.T) {
	want := []byte("mmdb-bytes")
	archive := geoLite2Archive(t, map[string][]byte{
		"GeoLite2-Country_20260429/LICENSE.txt":           []byte("license"),
		"GeoLite2-Country_20260429/GeoLite2-Country.mmdb": want,
	})

	got, err := ExtractCountryDatabase(bytes.NewReader(archive))
	if err != nil {
		t.Fatalf("ExtractCountryDatabase() error = %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("ExtractCountryDatabase() = %q, want %q", got, want)
	}
}

func TestExtractCountryDatabaseMissingMMDB(t *testing.T) {
	archive := geoLite2Archive(t, map[string][]byte{
		"GeoLite2-Country_20260429/LICENSE.txt": []byte("license"),
	})

	if _, err := ExtractCountryDatabase(bytes.NewReader(archive)); err == nil {
		t.Fatal("ExtractCountryDatabase() error = nil, want error")
	}
}

func TestRedirectPolicy(t *testing.T) {
	origin, _ := url.Parse(DefaultDownloadURL + "?license_key=private")
	via := []*http.Request{{URL: origin}}
	for _, tc := range []struct {
		dest string
		ok   bool
	}{
		{DefaultDownloadURL, true},
		{"https://" + maxMindStorage + "/signed", true},
		{"https://" + maxMindStorage + "/?license_key=private", false},
		{"http://download.maxmind.com/file", false},
		{"https://other.invalid/file", false},
		{"https://user:pass@download.maxmind.com/file", false},
	} {
		r, err := http.NewRequest("GET", tc.dest, nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Referer", origin.String())
		err = checkRedirect(r, via)
		if (err == nil) != tc.ok || r.Header.Get("Referer") != "" {
			t.Errorf("unexpected redirect decision for %s", r.URL.Host)
		}
	}
}

// Exercise net/http redirect handling without a listener or external network.
type testTransport struct{ handler http.HandlerFunc }

func (t testTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	t.handler(w, req)
	return w.Result(), nil
}

func TestDownload(t *testing.T) {
	archive := geoLite2Archive(t, map[string][]byte{"Country.mmdb": []byte("example")})
	client := *httpClient
	client.Transport = testTransport{handler: func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			if r.URL.Query().Get("license_key") != "hidden-value" {
				t.Error("missing key")
			}
			http.Redirect(w, r, "/file", http.StatusFound)
		case "/file":
			if r.Referer() != "" {
				t.Error("Referer sent")
			}
			if _, err := w.Write(archive); err != nil {
				t.Fatal(err)
			}
		default:
			http.Redirect(w, r, "http://example.invalid/"+r.URL.Query().Get("license_key"), http.StatusFound)
		}
	}}
	previous := httpClient
	httpClient = &client
	defer func() { httpClient = previous }()
	const serverURL = "https://mirror.invalid"
	cfg := Config{LicenseKey: "hidden-value", DownloadURL: serverURL + "/start"}
	data, _, err := DownloadCountryDatabase(context.Background(), cfg, time.Time{})
	if err != nil || string(data) != "example" {
		t.Fatalf("download: %v", err)
	}
	for _, endpoint := range []string{serverURL, "http://example.invalid", "https://hidden-value@host", "https://%zzhidden-value"} {
		cfg.DownloadURL = endpoint
		_, _, err = DownloadCountryDatabase(context.Background(), cfg, time.Time{})
		if err == nil || strings.Contains(err.Error(), "hidden-value") {
			t.Fatal("unsafe endpoint or error")
		}
	}
}

func TestArchiveLimits(t *testing.T) {
	archive := geoLite2Archive(t, map[string][]byte{"Country.mmdb": []byte("db")})
	for _, limits := range [][2]int64{{int64(len(archive) - 1), 4096}, {4096, 1024}} {
		if _, err := extractArchive(bytes.NewReader(archive), limits[0], limits[1]); err == nil {
			t.Fatal("accepted oversized archive")
		}
	}
	archive[len(archive)-1] ^= 1
	if _, err := ExtractCountryDatabase(bytes.NewReader(archive)); err == nil {
		t.Fatal("accepted corrupt gzip")
	}
}

func geoLite2Archive(t *testing.T, files map[string][]byte) []byte {
	t.Helper()

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)

	for name, data := range files {
		if err := tw.WriteHeader(&tar.Header{
			Name: name,
			Mode: 0o600,
			Size: int64(len(data)),
		}); err != nil {
			t.Fatalf("WriteHeader() error = %v", err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatalf("Write() error = %v", err)
		}
	}

	if err := tw.Close(); err != nil {
		t.Fatalf("tar Close() error = %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip Close() error = %v", err)
	}

	return buf.Bytes()
}

func TestCancelActiveDownload(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := *httpClient
	client.Transport = testTransport{handler: func(w http.ResponseWriter, r *http.Request) {
		cancel()
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
			t.Error("active request did not receive cancellation")
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}}
	previous := httpClient
	httpClient = &client
	defer func() { httpClient = previous }()
	if _, _, err := DownloadCountryDatabase(ctx, Config{LicenseKey: "test", DownloadURL: DefaultDownloadURL}, time.Time{}); err == nil {
		t.Fatal("cancelled download succeeded")
	}
}

func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for raw, want := range map[string]time.Duration{
		"7200": 2 * time.Hour, now.Add(30 * time.Minute).Format(http.TimeFormat): 30 * time.Minute,
		"": time.Hour, "bad": time.Hour, "0": time.Hour, "-1": time.Hour,
		"999999999999999": time.Hour, now.Add(-time.Hour).Format(http.TimeFormat): time.Hour,
	} {
		if got := retryAfter(raw, now); got != want {
			t.Errorf("%q: got %v, want %v", raw, got, want)
		}
	}
}

func TestRefreshHTTP(t *testing.T) {
	archive := geoLite2Archive(t, map[string][]byte{"Country.mmdb": []byte("example")})
	cfg := Config{LicenseKey: "test", DownloadURL: "https://mirror.invalid"}
	current := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	newer := current.Add(time.Hour)
	for _, tc := range []struct {
		name     string
		cached   time.Time
		head     int
		modified string
		get      int
		methods  string
	}{
		{"cold", time.Time{}, 0, "", 200, "GET"},
		{"same", current, 200, current.Format(http.TimeFormat), 0, "HEAD"},
		{"older", current, 200, current.Add(-time.Hour).Format(http.TimeFormat), 0, "HEAD"},
		{"updated", current, 200, newer.Format(http.TimeFormat), 200, "HEAD GET"},
		{"missing date", current, 200, "", 200, "HEAD GET"},
		{"invalid date", current, 200, "invalid", 200, "HEAD GET"},
		{"unsupported", current, 405, "", 200, "HEAD GET"},
		{"not implemented", current, 501, "", 200, "HEAD GET"},
		{"limited HEAD", current, 429, "", 0, "HEAD"},
		{"limited GET", time.Time{}, 0, "", 429, "GET"},
		{"failed HEAD", current, 503, "", 0, "HEAD"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var methods []string
			previous := httpClient
			defer func() { httpClient = previous }()
			client := *previous
			client.Transport = testTransport{handler: func(w http.ResponseWriter, r *http.Request) {
				methods = append(methods, r.Method)
				w.Header().Set("Retry-After", "7200")
				if r.Method == http.MethodHead {
					w.Header().Set("Last-Modified", tc.modified)
					w.WriteHeader(tc.head)
					return
				}
				w.Header().Set("Last-Modified", newer.Format(http.TimeFormat))
				w.WriteHeader(tc.get)
				_, _ = w.Write(archive)
			}}
			httpClient = &client
			data, stamp, err := DownloadCountryDatabase(context.Background(), cfg, tc.cached)
			if got := strings.Join(methods, " "); got != tc.methods {
				t.Fatalf("got %s, want %s", got, tc.methods)
			}
			if tc.get == 200 {
				if err != nil || string(data) != "example" || !stamp.Equal(newer) {
					t.Fatal(stamp, err)
				}
				return
			}
			if data != nil || !stamp.Equal(tc.cached) {
				t.Fatal("unexpected cache change")
			}
			if tc.head == 429 || tc.get == 429 {
				if limit, ok := err.(*RateLimitError); !ok || limit.RetryAfter != 2*time.Hour {
					t.Fatal(err)
				}
			} else if (err != nil) != (tc.head == 503) {
				t.Fatal(err)
			}
		})
	}
}
