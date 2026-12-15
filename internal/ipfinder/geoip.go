package ipfinder

import (
	"context"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/ski-company/traefik-xrealip-fixer/internal/config"
	"github.com/ski-company/traefik-xrealip-fixer/internal/mmdb"
	"github.com/ski-company/traefik-xrealip-fixer/internal/providers/geolite2"
)

type geoIPCache struct {
	mu          sync.RWMutex
	reader      *mmdb.Reader
	modified    time.Time // Only accessed by the shared refresh worker.
	settings    geolite2.Config
	downloadCtx context.Context
	cancel      context.CancelFunc
	refresh     refreshJob
	users       int
}

// Keep one reader per active set of credentials and endpoint, including
// interleaved router instances with different settings.
var geoMu sync.Mutex
var geoCaches = make(map[geolite2.Config]*geoIPCache)

func newGeoIPCache(ctx context.Context, cfg *config.Config) (*geoIPCache, error) {
	settings := geolite2.Config{LicenseKey: strings.TrimSpace(cfg.GeoLite2LicenseKey), DownloadURL: strings.TrimSpace(cfg.GeoLite2DownloadURL)}
	if settings.LicenseKey == "" {
		return nil, nil
	}
	if err := geolite2.ValidateEndpoint(settings.DownloadURL); err != nil {
		return nil, err
	}
	if settings.DownloadURL == "" {
		settings.DownloadURL = geolite2.DefaultDownloadURL
	}
	geoMu.Lock()
	cache := geoCaches[settings]
	if cache == nil {
		// The first router can disappear while others still use this cache.
		downloadCtx, cancel := context.WithCancel(context.Background())
		cache = &geoIPCache{settings: settings, downloadCtx: downloadCtx, cancel: cancel}
		geoCaches[settings] = cache
	}
	cache.users++
	geoMu.Unlock()
	context.AfterFunc(ctx, func() {
		geoMu.Lock()
		cache.users--
		last := cache.users == 0
		if last {
			delete(geoCaches, settings)
		}
		geoMu.Unlock()
		if last {
			cache.cancel()
		}
	})
	return cache, nil
}

func (g *geoIPCache) load() error {
	data, modified, err := geolite2.DownloadCountryDatabase(g.downloadCtx, g.settings, g.modified)
	if g.downloadCtx.Err() != nil {
		return g.downloadCtx.Err()
	}
	if err != nil || data == nil {
		return err
	}
	return g.publish(data, modified)
}

func (g *geoIPCache) publish(data []byte, modified time.Time) error {
	reader, err := mmdb.Open(data)
	if err != nil {
		return err
	}
	g.mu.Lock()
	g.reader = reader
	g.modified = modified
	g.mu.Unlock()
	return nil
}

func (g *geoIPCache) lookupCountryCode(ip netip.Addr) string {
	g.mu.RLock()
	reader := g.reader
	g.mu.RUnlock()
	if reader == nil {
		return ""
	}
	if !ip.IsValid() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return ""
	}
	return reader.LookupCountryCode(ip.AsSlice())
}
