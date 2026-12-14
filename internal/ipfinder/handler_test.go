package ipfinder

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ski-company/traefik-xrealip-fixer/internal/config"
	"github.com/ski-company/traefik-xrealip-fixer/internal/providers"
)

func TestForwarding(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Use only local test data.
	cfg := config.CreateConfig()
	cfg.DirectDepth = 2
	cfg.TrustedProxies = []string{"192.0.2.0/26"}
	cfg.TrustIP = map[string][]string{"cloudflare": {"198.51.100.11/32"}}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	f, err := New(ctx, next, cfg, "test")
	if err != nil {
		t.Fatal(err)
	}
	for c, network := range map[*rangeCache]string{&cf4: "192.0.2.64/26", &cf6: "2001:db8:1::/48", &cfn: "198.51.100.128/25"} {
		cache := c
		if err := cache.publish([]string{network}, time.Now()); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cache.mu.Lock(); cache.ranges = nil; cache.updated = time.Time{}; cache.mu.Unlock() })
	}
	for _, tc := range []struct {
		name, peer, xff, cdn, want, provider string
		status                               int
	}{
		{"direct", "203.0.113.5", "198.51.100.9", "", "203.0.113.5", "direct", 204},
		{"one proxy", "192.0.2.1", "198.51.100.7, 203.0.113.5", "", "203.0.113.5", "direct", 204},
		{"two proxies", "192.0.2.1", "[2001:db8::2]:443, 192.0.2.2", "", "2001:db8::2", "direct", 204},
		{"broken chain", "192.0.2.1", "203.0.113.5, broken", "", "192.0.2.1", "direct", 204},
		{"unknown peer", "203.0.113.5", "192.0.2.65", "CF-Connecting-IP", "", "unknown", 410},
		{"custom", "198.51.100.11", "", "CF-Connecting-IP", "203.0.113.15", "cloudflare", 204},
		{"cf4", "192.0.2.1", "192.0.2.65", "CF-Connecting-IP", "203.0.113.15", "cloudflare", 204},
		{"cf6", "192.0.2.1", "2001:db8:1::1", "CF-Connecting-IP", "203.0.113.15", "cloudflare", 204},
		{"aws", "192.0.2.1", "198.51.100.129", "CloudFront-Viewer-Address", "203.0.113.15", "cloudfront", 204},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/", nil)
			req.RemoteAddr = tc.peer + ":443"
			req.Header.Set("X-Forwarded-For", tc.xff)
			if tc.cdn != "" {
				req.Header.Set(tc.cdn, "203.0.113.15")
			}
			w := httptest.NewRecorder()
			f.ServeHTTP(w, req)
			if w.Code != tc.status || req.Header.Get("X-Real-IP") != tc.want || req.Header.Get("X-Forwarded-For") != tc.want || req.Header.Get("X-Realip-Fixer-Provider") != tc.provider {
				t.Fatalf("%d %v", w.Code, req.Header)
			}
		})
	}
}

func TestExpiredList(t *testing.T) {
	cf4.mu.Lock()
	previous := cf4.updated
	cf4.updated = time.Now().Add(-maxAge)
	cf4.mu.Unlock()
	defer func() { cf4.mu.Lock(); cf4.updated = previous; cf4.mu.Unlock() }()
	f := &Ipfinder{}
	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "192.0.2.65:443"
	req.Header.Set("CF-Connecting-IP", "203.0.113.15")
	w := httptest.NewRecorder()
	f.ServeHTTP(w, req)
	if w.Code != 503 || w.Header().Get("Retry-After") == "" {
		t.Fatal(w.Code)
	}
}

func TestProxyConfig(t *testing.T) {
	for _, proxies := range [][]string{nil, {"invalid"}, {"0.0.0.0/0"}, {"::/0"}} {
		cfg := config.CreateConfig()
		cfg.DirectDepth = 1
		cfg.TrustedProxies = proxies
		if _, err := New(context.Background(), nil, cfg, "test"); err == nil {
			t.Fatalf("accepted %v", proxies)
		}
	}
}

func TestInitialLoad(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cache  *rangeCache
		header string
		fail   bool
	}{
		{"cloudflare", &cf4, "CF-Connecting-IP", false},
		{"cloudfront", &cfn, "CloudFront-Viewer-Address", false},
		{"initial failure", &cf4, "CF-Connecting-IP", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := tc.cache
			defer func() {
				c.mu.Lock()
				c.ranges = nil
				c.updated = time.Time{}
				c.started = false
				c.openUntil = time.Time{}
				c.mu.Unlock()
			}()
			f := &Ipfinder{next: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })}
			send := func(status int, client, trusted string) {
				t.Helper()
				req := httptest.NewRequest("GET", "/", nil)
				req.RemoteAddr = "192.0.2.1:443"
				req.Header.Set(tc.header, "203.0.113.8")
				req.Header.Set("X-Country", "FR")
				req.Header.Set("X-Realip-Fixer-Trusted", "yes")
				w := httptest.NewRecorder()
				f.ServeHTTP(w, req)
				if w.Code != status || req.Header.Get("X-Real-IP") != client || req.Header.Get("X-Forwarded-For") != client || req.Header.Get("X-Realip-Fixer-Trusted") != trusted {
					t.Fatalf("got %d %v", w.Code, req.Header)
				}
				if status == 204 && trusted == "no" && (req.Header.Get(tc.header) != "" || req.Header.Get("X-Country") != "" || req.Header.Get("X-Realip-Fixer-Provider") != "unknown") {
					t.Fatal(req.Header)
				}
			}
			c.beginInitialLoad()
			deadline := c.openUntil
			c.beginInitialLoad()
			if !deadline.Equal(c.openUntil) {
				t.Fatal("router reload extended startup")
			}
			send(204, "192.0.2.1", "no")
			if tc.fail {
				if err := c.load(func() ([]string, error) { return nil, errors.New("offline") }); err == nil {
					t.Fatal("expected failure")
				}
				c.beginInitialLoad()
				send(503, "", "")
			}
			if err := c.load(func() ([]string, error) { return []string{"198.51.100.0/24"}, nil }); err != nil {
				t.Fatal(err)
			}
			send(410, "", "no")
			if err := c.load(func() ([]string, error) { return nil, errors.New("offline") }); err == nil {
				t.Fatal("expected failure")
			}
			send(410, "", "no")
			if err := c.publish([]string{"192.0.2.0/24"}, time.Now()); err != nil {
				t.Fatal(err)
			}
			send(204, "203.0.113.8", "yes")
		})
	}
}

func TestInitialWindowLimits(t *testing.T) {
	f := &Ipfinder{}
	now := time.Now()
	cfn.openUntil = now.Add(10 * time.Second)
	defer func() { cfn.openUntil = time.Time{} }()
	if f.checkEdge(providers.Cloudfront, net.ParseIP("2001:db8::1"), now) != edgePending {
		t.Fatal("expected provisional IPv6 access")
	}
	if f.checkEdge(providers.Cloudfront, net.ParseIP("192.0.2.1"), cfn.openUntil) != edgeUnavailable {
		t.Fatal("deadline exceeded")
	}
}

func TestStartupMode(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Exercise both policies against the same pending list without network I/O.
	cfg := config.CreateConfig()
	if cfg.StartupMode != "allowAll" {
		t.Fatal(cfg.StartupMode)
	}
	cfg.TrustIP = map[string][]string{"cloudfront": {"198.51.100.1/32"}}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	cfn.openUntil = time.Now().Add(10 * time.Second)
	defer func() { cfn.openUntil = time.Time{} }()
	for _, mode := range []string{"allowAll", "denyAll", ""} {
		cfg.StartupMode = mode
		f, err := New(ctx, next, cfg, "test")
		if err != nil {
			t.Fatal(err)
		}
		for _, peer := range []string{"192.0.2.1:443", "[2001:db8::1]:443", "198.51.100.1:443", "direct"} {
			req := httptest.NewRequest("GET", "/", nil)
			req.RemoteAddr = peer
			if peer == "direct" {
				req.RemoteAddr = "192.0.2.1:443"
			} else {
				req.Header.Set("CloudFront-Viewer-Address", "203.0.113.8:443")
			}
			w := httptest.NewRecorder()
			f.ServeHTTP(w, req)
			switch {
			case peer == "direct" || peer == "198.51.100.1:443":
				if w.Code != 204 || req.Header.Get("X-Realip-Fixer-Trusted") != "yes" {
					t.Fatalf("%q %s: %d %v", mode, peer, w.Code, req.Header)
				}
			case mode == "denyAll":
				if w.Code != 503 || w.Header().Get("Retry-After") == "" {
					t.Fatalf("%q %s: %d", mode, peer, w.Code)
				}
			default:
				if w.Code != 204 || req.Header.Get("X-Realip-Fixer-Trusted") != "no" {
					t.Fatalf("%q %s: %d %v", mode, peer, w.Code, req.Header)
				}
			}
		}
	}
	cfg.StartupMode = "invalid"
	if _, err := New(ctx, next, cfg, "test"); err == nil {
		t.Fatal("invalid mode accepted")
	}
}
