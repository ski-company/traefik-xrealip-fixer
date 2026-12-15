package cloudfront

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ski-company/traefik-xrealip-fixer/internal/providers"
)

const ClientIPHeaderName = "Cloudfront-Viewer-Address"

func Fetch() ([]string, error) {
	body, err := providers.Download("https://ip-ranges.amazonaws.com/ip-ranges.json", 8<<20)
	if err != nil {
		return nil, err
	}
	return parse(body)
}

type awsPrefix struct {
	Service string `json:"service"`
	IPv4    string `json:"ip_prefix"`
	IPv6    string `json:"ipv6_prefix"`
}

type awsRanges struct {
	IPv4 []awsPrefix `json:"prefixes"`
	IPv6 []awsPrefix `json:"ipv6_prefixes"`
}

func parse(body []byte) ([]string, error) {
	var data awsRanges
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, err
	}
	// Only servers that connect to origins may supply the viewer address.
	const origin = "CLOUDFRONT_ORIGIN_FACING"
	var ranges []string
	// Check the family before merging. The shared cache validates CIDR syntax.
	for _, entry := range data.IPv4 {
		if entry.Service == origin {
			if strings.Contains(entry.IPv4, ":") {
				return nil, fmt.Errorf("expected IPv4 in CloudFront ip_prefix")
			}
			ranges = append(ranges, entry.IPv4)
		}
	}
	v4Count := len(ranges)
	for _, entry := range data.IPv6 {
		if entry.Service == origin {
			if !strings.Contains(entry.IPv6, ":") {
				return nil, fmt.Errorf("expected IPv6 in CloudFront ipv6_prefix")
			}
			ranges = append(ranges, entry.IPv6)
		}
	}
	if v4Count == 0 || len(ranges) == v4Count {
		return nil, fmt.Errorf("incomplete CloudFront origin ranges")
	}
	return ranges, nil
}
