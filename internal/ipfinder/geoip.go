package ipfinder

import (
	"context"
	"net/netip"
	"strings"
	"sync"

	"github.com/ski-company/traefik-xrealip-fixer/internal/config"
	"github.com/ski-company/traefik-xrealip-fixer/internal/mmdb"
	"github.com/ski-company/traefik-xrealip-fixer/internal/providers/geolite2"
)

type geoIPCache struct {
	mu       sync.RWMutex
	reader   *mmdb.Reader
	settings geolite2.Config
	refresh  refreshJob
	users    int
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
		cache = &geoIPCache{settings: settings}
		geoCaches[settings] = cache
	}
	cache.users++
	geoMu.Unlock()
	context.AfterFunc(ctx, func() {
		geoMu.Lock()
		cache.users--
		if cache.users == 0 {
			delete(geoCaches, settings)
		}
		geoMu.Unlock()
	})
	return cache, nil
}

func (g *geoIPCache) load() error {
	data, err := geolite2.DownloadCountryDatabase(g.settings)
	if err != nil {
		return err
	}
	reader, err := mmdb.Open(data)
	if err != nil {
		return err
	}
	g.mu.Lock()
	g.reader = reader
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
