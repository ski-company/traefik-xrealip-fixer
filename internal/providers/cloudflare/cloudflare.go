package cloudflare

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

const ClientIPHeaderName = "CF-Connecting-IP"

var httpClient = &http.Client{Timeout: 10 * time.Second}

// Fetch keeps the two independently published address families separate.
func Fetch(family string) ([]string, error) {
	resp, err := httpClient.Get("https://www.cloudflare.com/ips-" + family)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	const limit = 1 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if len(body) > limit {
		return nil, fmt.Errorf("oversized Cloudflare list")
	}
	return parse(body, family)
}

func parse(body []byte, family string) ([]string, error) {
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	for _, line := range lines {
		ip, _, err := net.ParseCIDR(strings.TrimSpace(line))
		if err != nil || (ip.To4() != nil) != (family == "v4") {
			return nil, fmt.Errorf("invalid Cloudflare %s list", family)
		}
	}
	return lines, nil
}
