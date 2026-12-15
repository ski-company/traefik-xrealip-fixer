package ipfinder

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ski-company/traefik-xrealip-fixer/internal/config"
	"github.com/ski-company/traefik-xrealip-fixer/internal/mmdb"
	"github.com/ski-company/traefik-xrealip-fixer/internal/providers/geolite2"
	"github.com/ski-company/traefik-xrealip-fixer/internal/providers/s3"
)

type geoSettings struct {
	source geolite2.Config
	store  s3.Config
}

type geoIPCache struct {
	mu          sync.RWMutex
	reader      *mmdb.Reader
	tag         string    // S3 ETag of the installed reader.
	modified    time.Time // MaxMind Last-Modified, independent of S3 upload time.
	settings    geoSettings
	downloadCtx context.Context
	cancel      context.CancelFunc
	refresh     refreshJob
	users       int
}

// Keep one reader per active set of credentials and endpoint, including
// interleaved router instances with different settings.
var geoMu sync.Mutex
var geoCaches = make(map[geoSettings]*geoIPCache)

func newGeoIPCache(ctx context.Context, cfg *config.Config) (*geoIPCache, error) {
	if !cfg.GeoLite2Enabled && !cfg.GeoLite2S3 {
		return nil, nil
	}
	source := geolite2.Config{
		LicenseKey:  strings.TrimSpace(os.Getenv("XREALIP_GEOLITE2_LICENSE_KEY")),
		DownloadURL: strings.TrimSpace(cfg.GeoLite2DownloadURL),
	}
	if source.LicenseKey == "" {
		return nil, errors.New("missing XREALIP_GEOLITE2_LICENSE_KEY")
	}
	// A middleware must not be able to redirect a pod secret to an arbitrary host.
	if source.DownloadURL == "" {
		source.DownloadURL = geolite2.DefaultDownloadURL
	} else if source.DownloadURL != geolite2.DefaultDownloadURL {
		if cfg.GeoLite2S3 || source.DownloadURL != os.Getenv("XREALIP_GEOLITE2_DOWNLOAD_URL") {
			return nil, errors.New("unapproved geoLite2DownloadURL")
		}
		if err := geolite2.ValidateEndpoint(source.DownloadURL); err != nil {
			return nil, err
		}
	}
	var store s3.Config
	if cfg.GeoLite2S3 {
		var err error
		store, err = s3.FromEnv()
		if err != nil {
			return nil, err
		}
	}
	settings := geoSettings{source: source, store: store}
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
	if g.settings.store.Enabled() {
		err := g.syncS3()
		if g.downloadCtx.Err() != nil {
			return g.downloadCtx.Err()
		}
		return err
	}
	data, modified, err := geolite2.DownloadCountryDatabase(g.downloadCtx, g.settings.source, g.modified)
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
	g.install(reader, modified, "")
	return nil
}

func (g *geoIPCache) install(reader *mmdb.Reader, modified time.Time, tag string) {
	g.mu.Lock()
	g.tag = tag
	g.reader = reader
	g.modified = modified
	g.mu.Unlock()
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
