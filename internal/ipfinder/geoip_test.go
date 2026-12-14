package ipfinder

import (
	"context"
	"github.com/ski-company/traefik-xrealip-fixer/internal/config"
	"testing"
	"time"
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
