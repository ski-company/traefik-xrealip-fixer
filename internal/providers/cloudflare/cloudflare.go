package cloudflare

import (
	"strings"

	"github.com/ski-company/traefik-xrealip-fixer/internal/providers"
)

const ClientIPHeaderName = "CF-Connecting-IP"

func Fetch(family string) ([]string, error) {
	body, err := providers.Download("https://www.cloudflare.com/ips-"+family, 1<<20)
	if err != nil {
		return nil, err
	}
	// The cache validates the address family while parsing each prefix.
	return strings.Split(strings.TrimSpace(string(body)), "\n"), nil
}
