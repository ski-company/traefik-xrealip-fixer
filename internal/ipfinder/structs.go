package ipfinder

import (
	"net"
	"net/http"

	"github.com/ski-company/traefik-xrealip-fixer/internal/providers"
)

type Ipfinder struct {
	denyDuringStartup bool
	next              http.Handler
	proxies           []*net.IPNet
	extra             map[providers.Provider][]*net.IPNet
	directDepth       int
	geoIP             *geoIPCache
}
