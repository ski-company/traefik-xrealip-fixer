package ipfinder

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"time"

	"github.com/ski-company/traefik-xrealip-fixer/internal/config"
	"github.com/ski-company/traefik-xrealip-fixer/internal/logger"
	"github.com/ski-company/traefik-xrealip-fixer/internal/providers"
)

func New(ctx context.Context, next http.Handler, cfg *config.Config, name string) (*Ipfinder, error) {
	if cfg == nil {
		return nil, fmt.Errorf("config is required")
	}
	switch cfg.StartupMode {
	case "", config.StartupAllowAll, config.StartupDenyAll:
	default:
		return nil, fmt.Errorf("%s: invalid startupMode %q, expected allowAll or denyAll", name, cfg.StartupMode)
	}
	if cfg.DirectDepth < 0 || (cfg.DirectDepth > 0 && len(cfg.TrustedProxies) == 0) {
		return nil, fmt.Errorf("%s: directDepth must be non-negative and requires trustedProxies when positive", name)
	}
	proxies, err := parseRanges(cfg.TrustedProxies)
	if err != nil {
		return nil, fmt.Errorf("trustedProxies: %w", err)
	}
	f := &Ipfinder{
		denyDuringStartup: cfg.StartupMode == config.StartupDenyAll,
		next:              next,
		proxies:           proxies,
		directDepth:       cfg.DirectDepth,
		extra:             make(map[providers.Provider][]netip.Prefix),
	}
	for key, values := range cfg.TrustIP {
		p := providers.Provider(key)
		if p != providers.Cloudflare && p != providers.Cloudfront {
			return nil, fmt.Errorf("invalid trustip provider %q", key)
		}
		ranges, err := parseRanges(values)
		if err != nil {
			return nil, fmt.Errorf("trustip.%s: %w", key, err)
		}
		f.extra[p] = ranges
	}
	interval := cfg.RefreshInterval
	if interval == "" {
		interval = config.DefaultRefreshInterval
	}
	ttl, err := time.ParseDuration(interval)
	if err != nil || ttl < time.Second || ttl >= maxAge {
		return nil, fmt.Errorf("refreshInterval must be at least 1s and less than %s", maxAge)
	}
	f.geoIP, err = newGeoIPCache(ctx, cfg)
	if err != nil {
		return nil, err
	}
	f.rejections.Middleware = name
	f.rejections.Debug = cfg.Debug
	if !cfg.AutoRefresh {
		logger.LogWarn("autoRefresh disabled, CDN requests may return 503 when shared lists expire", "middleware", name, "maxAge", maxAge.String())
	}
	startRefresh(ctx, ttl, cfg.AutoRefresh, f.geoIP)
	return f, nil
}
