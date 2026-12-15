package ipfinder

import (
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/ski-company/traefik-xrealip-fixer/internal/helper"
	"github.com/ski-company/traefik-xrealip-fixer/internal/providers"
	"github.com/ski-company/traefik-xrealip-fixer/internal/providers/cloudflare"
	"github.com/ski-company/traefik-xrealip-fixer/internal/providers/cloudfront"
)

func (f *Ipfinder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := r.Header
	peer := helper.SocketIP(r.RemoteAddr)
	source, resolved := f.sourceIP(h, peer)
	cf, aws := h.Values(cloudflare.ClientIPHeaderName), h.Values(cloudfront.ClientIPHeaderName)
	if len(cf)+len(aws) > 0 {
		h.Del(cloudflare.ClientIPHeaderName)
		h.Del(cloudfront.ClientIPHeaderName)
	}
	if !source.IsValid() {
		f.reject(w, h, providers.Unknown, "invalid_source", peer, source)
		return
	}
	if !resolved {
		if len(cf)+len(aws) > 0 {
			f.reject(w, h, providers.Unknown, "invalid_proxy_chain", peer, source)
			return
		}
		f.forward(w, r, providers.Unknown, source)
		return
	}
	if len(cf)+len(aws) == 0 {
		f.forward(w, r, providers.Direct, source)
		return
	}
	if len(cf) > 0 && len(aws) > 0 {
		f.reject(w, h, providers.Unknown, "conflicting_headers", peer, source)
		return
	}
	provider, values := providers.Cloudflare, cf
	if len(aws) > 0 {
		provider, values = providers.Cloudfront, aws
	}
	if len(values) != 1 {
		f.reject(w, h, provider, "duplicate_header", peer, source)
		return
	}
	switch f.checkEdge(provider, source, time.Now()) {
	case edgePending:
		// Never consume an unverified visitor address during startup.
		f.forward(w, r, providers.Unknown, source)
		return
	case edgeUnavailable:
		helper.CleanInboundForwardingHeaders(h)
		f.rejections.Record(provider, "ranges_unavailable", peer, source)
		w.Header().Set("Retry-After", "30")
		http.Error(w, "CDN ranges unavailable", http.StatusServiceUnavailable)
		return
	case edgeRejected:
		f.reject(w, h, provider, "untrusted_edge", peer, source)
		return
	}
	raw := strings.TrimSpace(values[0])
	var visitor netip.Addr
	if provider == providers.Cloudflare {
		visitor = helper.ParseIP(raw)
	} else {
		visitor = helper.ViewerIP(raw)
	}
	if !visitor.IsValid() {
		f.reject(w, h, provider, "invalid_visitor", peer, source)
		return
	}
	f.forward(w, r, provider, visitor)
}

// A proxy is a fallback address, never a resolved client. Stop as soon
// as we reach a non-proxy, ignoring any earlier XFF entries.
func (f *Ipfinder) sourceIP(h http.Header, peer netip.Addr) (netip.Addr, bool) {
	if f.directDepth == 0 || !contains(f.proxies, peer) {
		return peer, peer.IsValid()
	}
	values := h.Values(helper.XForwardedFor)
	if len(values) != 1 {
		return peer, false
	}
	rest := values[0]
	for i := 0; i < f.directDepth && rest != ""; i++ {
		end := strings.LastIndexByte(rest, ',')
		ip := helper.ForwardedIP(strings.TrimSpace(rest[end+1:]))
		if !ip.IsValid() {
			break
		}
		if !contains(f.proxies, ip) {
			return ip, true
		}
		peer = ip
		if end < 0 {
			break
		}
		rest = rest[:end]
	}
	return peer, false
}

func (f *Ipfinder) forward(w http.ResponseWriter, r *http.Request, provider providers.Provider, ip netip.Addr) {
	h := r.Header
	// Set replaces every incoming value, so only delete optional headers.
	h.Del(helper.Forwarded)
	h.Del(helper.XCountry)
	trusted := "yes"
	if provider == providers.Unknown {
		trusted = "no"
	} else if f.geoIP != nil {
		if code := f.geoIP.lookupCountryCode(ip); code != "" {
			h.Set(helper.XCountry, code)
		}
	}
	h.Set(helper.XRealipFixerTrusted, trusted)
	h.Set(helper.XRealipFixerProvider, string(provider))
	addr := ip.String()
	h.Set(helper.XForwardedFor, addr)
	h.Set(helper.XRealIP, addr)
	f.next.ServeHTTP(w, r)
}

func (f *Ipfinder) reject(w http.ResponseWriter, h http.Header, p providers.Provider, reason string, peer, edge netip.Addr) {
	helper.CleanInboundForwardingHeaders(h)
	f.rejections.Record(p, reason, peer, edge)
	h.Set(helper.XRealipFixerTrusted, "no")
	h.Set(helper.XRealipFixerProvider, "unknown")
	http.Error(w, "Untrusted request", http.StatusGone)
}
