package helper

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

const (
	XRealIP              = "X-Real-Ip"
	XForwardedFor        = "X-Forwarded-For"
	Forwarded            = "Forwarded"
	XRealipFixerTrusted  = "X-Realip-Fixer-Trusted"
	XRealipFixerProvider = "X-Realip-Fixer-Provider"
	XCountry             = "X-Country"
)

// CleanInboundForwardingHeaders removes spoofable forwarding headers.
// We always set trusted values ourselves after validation.
func CleanInboundForwardingHeaders(h http.Header) {
	h.Del(XRealIP)
	h.Del(XForwardedFor)
	h.Del(Forwarded)
	h.Del(XRealipFixerTrusted)
	h.Del(XRealipFixerProvider)
	h.Del(XCountry)
}

// ParseIP normalizes IPv4-mapped addresses and excludes IPv6 zone IDs.
func ParseIP(raw string) netip.Addr {
	ip, err := netip.ParseAddr(raw)
	if err != nil || ip.Zone() != "" {
		return netip.Addr{}
	}
	return ip.Unmap()
}

// SocketIP accepts net/http RemoteAddr and bare addresses from local handlers.
func SocketIP(raw string) netip.Addr {
	if addr, err := netip.ParseAddrPort(raw); err == nil {
		return addr.Addr().WithZone("").Unmap()
	}
	return ParseIP(raw)
}

// ForwardedIP treats a bare IPv6 token as an address. IPv6 with a port
// must use brackets in XFF.
func ForwardedIP(raw string) netip.Addr {
	if ip := ParseIP(raw); ip.IsValid() {
		return ip
	}
	host, port, err := net.SplitHostPort(raw)
	if err != nil || !validPort(port) {
		return netip.Addr{}
	}
	return ParseIP(host)
}

// ViewerIP expects CloudFront's mandatory decimal source port. Splitting
// at the last colon also handles IPv6 sent without brackets.
func ViewerIP(raw string) netip.Addr {
	i := strings.LastIndexByte(raw, ':')
	if i <= 0 || !validPort(raw[i+1:]) {
		return netip.Addr{}
	}
	host := raw[:i]
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") && strings.Contains(host, ":") {
		host = host[1 : len(host)-1]
	}
	return ParseIP(host)
}

func validPort(s string) bool {
	if len(s) == 0 || len(s) > 5 {
		return false
	}
	port := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
		port = port*10 + int(s[i]-'0')
	}
	return port > 0 && port <= 65535
}
