package ipfinder

import (
	"net"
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
}

// Share the common configuration without keeping obsolete keys forever.
// Existing handlers keep their own cache when settings change.
var geoMu sync.Mutex
var currentGeo *geoIPCache

func newGeoIPCache(cfg *config.Config) *geoIPCache {
	settings := geolite2.Config{LicenseKey: strings.TrimSpace(cfg.GeoLite2LicenseKey), DownloadURL: strings.TrimSpace(cfg.GeoLite2DownloadURL)}
	if settings.LicenseKey == "" {
		return nil
	}
	geoMu.Lock()
	defer geoMu.Unlock()
	if currentGeo == nil || currentGeo.settings != settings {
		currentGeo = &geoIPCache{settings: settings}
	}
	return currentGeo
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

func (f *Ipfinder) lookupCountryCode(clientIP string) string {
	g := f.geoIP
	if g == nil {
		return ""
	}
	g.mu.RLock()
	reader := g.reader
	g.mu.RUnlock()
	if reader == nil {
		return ""
	}
	ip := net.ParseIP(clientIP)
	if ip == nil || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return ""
	}
	return strings.ToUpper(strings.TrimSpace(reader.LookupCountryCode(ip)))
}
