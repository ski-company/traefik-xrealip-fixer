package ipfinder

import (
	"net/http"
	"net/netip"

	"github.com/ski-company/traefik-xrealip-fixer/internal/logger"
	"github.com/ski-company/traefik-xrealip-fixer/internal/providers"
)

type Ipfinder struct {
	rejections        logger.Rejections
	denyDuringStartup bool
	next              http.Handler
	proxies           []netip.Prefix
	extra             map[providers.Provider][]netip.Prefix
	directDepth       int
	geoIP             *geoIPCache
}
