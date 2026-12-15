package ipfinder

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/ski-company/traefik-xrealip-fixer/internal/config"
	"github.com/ski-company/traefik-xrealip-fixer/internal/providers/geolite2"
	"github.com/ski-company/traefik-xrealip-fixer/internal/providers/s3"
)

func testSettings(t *testing.T) geoSettings {
	t.Helper()
	t.Setenv("XREALIP_GEOLITE2_LICENSE_KEY", "test-license")
	t.Setenv("XREALIP_S3_BUCKET", "staging-cache")
	t.Setenv("XREALIP_S3_REGION", "eu-west-3")
	t.Setenv("XREALIP_AWS_ACCESS_KEY_ID", "TESTKEY")
	t.Setenv("XREALIP_AWS_SECRET_ACCESS_KEY", "dummysecret")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	g, err := newGeoIPCache(ctx, &config.Config{GeoLite2S3: true})
	if err != nil {
		t.Fatal(err)
	}
	return g.settings
}

func TestGeoS3Config(t *testing.T) {
	staging := testSettings(t)
	t.Setenv("XREALIP_S3_BUCKET", "prod-cache")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	prod, err := newGeoIPCache(ctx, &config.Config{GeoLite2S3: true})
	if err != nil || staging == prod.settings {
		t.Fatal("buckets must have independent caches")
	}
	if g, err := newGeoIPCache(ctx, &config.Config{}); g != nil || err != nil {
		t.Fatal("unexpected automatic opt-in")
	}
	t.Setenv("XREALIP_GEOLITE2_DOWNLOAD_URL", "https://other.invalid")
	if _, err := newGeoIPCache(ctx, &config.Config{GeoLite2S3: true, GeoLite2DownloadURL: "https://other.invalid"}); err == nil {
		t.Fatal("S3 must use the official endpoint")
	}
	for _, key := range []string{"XREALIP_GEOLITE2_LICENSE_KEY", "XREALIP_S3_BUCKET", "XREALIP_S3_REGION", "XREALIP_AWS_ACCESS_KEY_ID", "XREALIP_AWS_SECRET_ACCESS_KEY"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, "")
			if _, err := newGeoIPCache(ctx, &config.Config{GeoLite2S3: true}); err == nil {
				t.Fatal("missing setting accepted")
			}
		})
	}
}

// Simulate conditional S3 writes and a rate-limited MaxMind endpoint.
type geoTransport struct {
	mu      sync.Mutex
	objects map[string][]byte
	calls   int
	offline bool
	archive []byte
}

func (m *geoTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := httptest.NewRecorder()
	switch r.URL.Host {
	case "download.maxmind.com":
		m.calls++
		if m.archive != nil {
			w.Header().Set("Last-Modified", "Wed, 21 Oct 2015 07:28:00 GMT")
			if r.Method == http.MethodGet {
				_, _ = w.Write(m.archive)
			}
			return w.Result(), nil
		}
		w.Header().Set("Retry-After", "7200")
		w.WriteHeader(429)
	case "staging-cache.s3.eu-west-3.amazonaws.com":
		if m.offline || r.Header.Get("Authorization") == "" {
			w.WriteHeader(403)
			break
		}
		data := m.objects[r.URL.Path]
		tag := fmt.Sprintf(`"%x"`, sha256.Sum256(data))
		if r.Method == http.MethodPut {
			if (data == nil && r.Header.Get("If-None-Match") != "*") || (data != nil && r.Header.Get("If-Match") != tag) {
				w.WriteHeader(412)
				break
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				return nil, err
			}
			m.objects[r.URL.Path] = body
			w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(body)))
		} else if data == nil {
			w.WriteHeader(404)
		} else if r.Header.Get("If-None-Match") == tag {
			w.WriteHeader(304)
		} else {
			w.Header().Set("ETag", tag)
			_, _ = w.Write(data)
		}
	default:
		return nil, fmt.Errorf("unexpected host")
	}
	return w.Result(), nil
}

func TestGeoS3Coordination(t *testing.T) {
	settings := testSettings(t)
	mock := &geoTransport{objects: make(map[string][]byte)}
	previous := http.DefaultTransport
	http.DefaultTransport = mock
	defer func() { http.DefaultTransport = previous }()
	pod := func() *geoIPCache {
		return &geoIPCache{downloadCtx: context.Background(), settings: settings, refresh: refreshJob{interval: time.Hour}}
	}
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if pod().load() == nil {
				t.Error("empty cache accepted during rate limit")
			}
		}()
	}
	wg.Wait()
	if mock.calls != 1 {
		t.Fatalf("got %d upstream calls", mock.calls)
	}

	// A replacement pod can use the database during the shared cooldown.
	db := testCountryDB()
	mock.objects["/"+s3.Database] = db
	g := pod()
	if limit, ok := g.load().(*geolite2.RateLimitError); !ok || limit.RetryAfter < 119*time.Minute {
		t.Fatal("cooldown lost")
	}
	if g.lookupCountryCode(netip.MustParseAddr("1.2.3.4")) != "FR" {
		t.Fatal("warm database missing")
	}
	first := g.reader
	key := "/" + s3.State
	state, err := json.Marshal(geoState{DatabaseTag: g.tag, Checked: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	mock.objects[key] = state
	if err := g.load(); err != nil || first != g.reader || mock.calls != 1 {
		t.Fatal("unchanged object reloaded", err)
	}
	mock.offline = true
	if g.load() == nil || first != g.reader || mock.calls != 1 {
		t.Fatal("S3 outage lost cache or bypassed coordination")
	}
	mock.offline = false
	mock.objects["/"+s3.Database] = []byte("corrupt")
	mock.objects[key] = []byte(`{"leaseUntil":"2000-01-01T00:00:00Z"}`)
	if g.load() == nil || first != g.reader || mock.calls != 2 {
		t.Fatal("expired lease did not allow repair or bad data replaced reader")
	}
}

func testCountryDB() []byte {
	db := append([]byte{0, 0, 17, 0, 0, 1}, make([]byte, 16)...)
	db = append(db, []byte("\xe1\x47country\xe1\x48iso_code\x42FR\xab\xcd\xefMaxMind.com\xe4\x4ddatabase_type\x50GeoLite2-Country\x4anode_count\xc1\x01\x4brecord_size\xa1\x18\x4aip_version\xa1\x04")...)
	return db
}

func TestGeoS3Publication(t *testing.T) {
	db := testCountryDB()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "Country.mmdb", Size: int64(len(db))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(db); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	mock := &geoTransport{objects: make(map[string][]byte), archive: buf.Bytes()}
	previous := http.DefaultTransport
	http.DefaultTransport = mock
	defer func() { http.DefaultTransport = previous }()
	settings := testSettings(t)
	first := &geoIPCache{downloadCtx: context.Background(), settings: settings, refresh: refreshJob{interval: time.Hour}}
	if err := first.load(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(mock.objects["/"+s3.Database], db) || first.modified.IsZero() {
		t.Fatal("missing database or timestamp")
	}
	second := &geoIPCache{downloadCtx: context.Background(), settings: settings, refresh: refreshJob{interval: time.Hour}}
	if err := second.load(); err != nil || second.reader == nil || second.tag != first.tag || mock.calls != 1 {
		t.Fatal("warm start", err)
	}
	second.refresh.interval = 0
	if err := second.load(); err != nil || mock.calls != 2 {
		t.Fatal("expected only a HEAD for the unchanged database", err)
	}
}
