package ipfinder

import (
	"context"
	"testing"
	"time"

	"github.com/ski-company/traefik-xrealip-fixer/internal/config"
	"github.com/ski-company/traefik-xrealip-fixer/internal/mmdb"
)

func TestGeoCacheIsolation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	get := func(key string) *geoIPCache {
		g, err := newGeoIPCache(ctx, &config.Config{GeoLite2LicenseKey: key})
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	first := get("one")
	if first == nil || get("") != nil || get("two") == first || get("one") != first {
		t.Fatal("cache isolation failed")
	}
	if _, err := newGeoIPCache(ctx, &config.Config{GeoLite2LicenseKey: "one", GeoLite2DownloadURL: "http://example.invalid"}); err == nil {
		t.Fatal("accepted HTTP")
	}
	cancel()
	deadline := time.Now().Add(time.Second)
	for {
		geoMu.Lock()
		remaining := len(geoCaches)
		geoMu.Unlock()
		if remaining == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("unused caches retained")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestGeoDownloadLifetime(t *testing.T) {
	first, stopFirst := context.WithCancel(context.Background())
	defer stopFirst()
	second, stopSecond := context.WithCancel(context.Background())
	defer stopSecond()
	cfg := &config.Config{GeoLite2LicenseKey: "shared"}
	cache, err := newGeoIPCache(first, cfg)
	if err != nil {
		t.Fatal(err)
	}
	other, err := newGeoIPCache(second, cfg)
	if err != nil || other != cache {
		t.Fatal("expected shared cache")
	}
	stopFirst()
	deadline := time.Now().Add(time.Second)
	for {
		geoMu.Lock()
		users := cache.users
		geoMu.Unlock()
		if users == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("first router still registered")
		}
		time.Sleep(time.Millisecond)
	}
	if cache.downloadCtx.Err() != nil {
		t.Fatal("second router lost its download")
	}
	stopSecond()
	select {
	case <-cache.downloadCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("last router did not cancel the download")
	}
	if _, retry := cache.refresh.attempt("GeoLite2", time.Hour, cache.load); retry || !cache.refresh.lastSuccess.IsZero() {
		t.Fatal("cancelled download scheduled a retry or counted as a success")
	}
}

func TestInvalidGeoUpdateRetainsReader(t *testing.T) {
	current := &mmdb.Reader{}
	cache := &geoIPCache{reader: current}
	if err := cache.publish([]byte("invalid")); err == nil || cache.reader != current {
		t.Fatal("invalid update replaced the active reader")
	}
}
