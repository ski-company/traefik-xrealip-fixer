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
	data, err := DownloadCountryDatabase(context.Background(), cfg)
	if err != nil || string(data) != "example" {
		t.Fatalf("download: %v", err)
	}
	for _, endpoint := range []string{serverURL, "http://example.invalid", "https://hidden-value@host", "https://%zzhidden-value"} {
		cfg.DownloadURL = endpoint
		_, err = DownloadCountryDatabase(context.Background(), cfg)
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
	if _, err := DownloadCountryDatabase(ctx, Config{LicenseKey: "test", DownloadURL: DefaultDownloadURL}); err == nil {
		t.Fatal("cancelled download succeeded")
	}
}
