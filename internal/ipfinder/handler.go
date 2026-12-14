package ipfinder

import (
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/ski-company/traefik-xrealip-fixer/internal/helper"
	"github.com/ski-company/traefik-xrealip-fixer/internal/logger"
	"github.com/ski-company/traefik-xrealip-fixer/internal/providers"
	"github.com/ski-company/traefik-xrealip-fixer/internal/providers/cloudflare"
	"github.com/ski-company/traefik-xrealip-fixer/internal/providers/cloudfront"
)

// ServeHTTP is the middleware entrypoint.
func (ipFinder *Ipfinder) ServeHTTP(rw http.ResponseWriter, req *http.Request) {
	peer := helper.ParseSocketIP(req.RemoteAddr)
	source := ipFinder.sourceIP(req, peer)
	matched := detectProvider(req)

	// Step 1: direct path (no provider hints)
	if matched == providers.Unknown {
		helper.CleanInboundForwardingHeaders(req.Header)
		ipFinder.applyTrusted(req, providers.Unknown, source)
		ipFinder.next.ServeHTTP(rw, req)
		return
	}

	providerEdgeIP := net.ParseIP(source)

	helper.CleanInboundForwardingHeaders(req.Header)

	// Step 2: validate the selected edge against the advertised provider
	switch ipFinder.checkEdge(matched, providerEdgeIP, time.Now()) {
	case edgePending:
		// Keep the site available without trusting an unverified visitor header.
		markUnverified(req)
		req.Header.Set(helper.XRealIP, source)
		req.Header.Set(helper.XForwardedFor, source)
		ipFinder.next.ServeHTTP(rw, req)
		return
	case edgeUnavailable:
		rw.Header().Set("Retry-After", "30")
		http.Error(rw, "CDN ranges unavailable", http.StatusServiceUnavailable)
		return
	case edgeRejected:
		ipFinder.rejectUntrusted(rw, req, source)
		return
	}

	// Step 3: resolve client IP from provider header (fallback to edge)
	clientIP := ipFinder.resolveClientIP(matched, req, source)
	ipFinder.applyTrusted(req, matched, clientIP)

	ipFinder.next.ServeHTTP(rw, req)
}

// detectProvider inspects headers to decide which provider hinted the request.
func detectProvider(req *http.Request) providers.Provider {
	switch {
	case req.Header.Get(cloudflare.ClientIPHeaderName) != "":
		return providers.Cloudflare
	case req.Header.Get(cloudfront.ClientIPHeaderName) != "":
		return providers.Cloudfront
	default:
		return providers.Unknown
	}
}

// sourceIP walks only a continuous chain of trusted proxies. Each must
// append its peer to XFF. Stop at the first untrusted hop, including a CDN.
func (f *Ipfinder) sourceIP(req *http.Request, peer string) string {
	if f.directDepth == 0 || len(f.proxies) == 0 {
		return peer
	}
	values := req.Header.Values(helper.XForwardedFor)
	if len(values) != 1 {
		return peer
	}
	rest := values[0]
	for i := 0; i < f.directDepth && rest != "" && contains(f.proxies, net.ParseIP(peer)); i++ {
		end := strings.LastIndexByte(rest, ',')
		token := strings.TrimSpace(rest[end+1:])
		ip := net.ParseIP(token)
		if ip == nil {
			host, port, err := net.SplitHostPort(token)
			if err != nil || !validPort(port) || net.ParseIP(host) == nil {
				break
			}
			token = host
		}
		peer = token
		if end < 0 {
			break
		}
		rest = rest[:end]
	}
	return peer
}

func validPort(s string) bool {
	if len(s) == 0 || len(s) > 5 {
		return false
	}
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
		n = n*10 + int(s[i]-'0')
	}
	return n > 0 && n <= 65535
}

// resolveClientIP pulls the client IP from the provider header; falls back to the validated edge.
func (ipFinder *Ipfinder) resolveClientIP(provider providers.Provider, req *http.Request, fallback string) string {
	var headerName string
	switch provider {
	case providers.Cloudflare:
		headerName = cloudflare.ClientIPHeaderName
	case providers.Cloudfront:
		headerName = cloudfront.ClientIPHeaderName
	}
	if headerName != "" {
		if ip := helper.ExtractClientIP(req.Header.Get(headerName)); net.ParseIP(ip) != nil {
			return ip
		}
	}
	return fallback
}

// applyTrusted writes trusted headers and forwarding info.
func (ipFinder *Ipfinder) applyTrusted(req *http.Request, provider providers.Provider, clientIP string) {
	req.Header.Set(helper.XRealipFixerTrusted, "yes")
	switch provider {
	case providers.Cloudflare:
		req.Header.Set(helper.XRealipFixerProvider, "cloudflare")
	case providers.Cloudfront:
		req.Header.Set(helper.XRealipFixerProvider, "cloudfront")
	default:
		req.Header.Set(helper.XRealipFixerProvider, "direct")
	}
	helper.AppendXFF(req.Header, clientIP)
	req.Header.Set(helper.XRealIP, clientIP)
	if countryCode := ipFinder.lookupCountryCode(clientIP); countryCode != "" {
		req.Header.Set(helper.XCountry, countryCode)
	}
}

// rejectUntrusted clears spoofable headers and stops the chain.
func (ipFinder *Ipfinder) rejectUntrusted(rw http.ResponseWriter, req *http.Request, socketIP string) {
	logger.LogWarn("Untrusted request from", "remote", socketIP)
	markUnverified(req)
	http.Error(rw, "You didn't say the magic word", http.StatusGone)
}

func markUnverified(req *http.Request) {
	req.Header.Set(helper.XRealipFixerTrusted, "no")
	req.Header.Set(helper.XRealipFixerProvider, "unknown")
	req.Header.Del(helper.XCountry)
	req.Header.Del(cloudflare.ClientIPHeaderName)
	req.Header.Del(cloudfront.ClientIPHeaderName)
}
