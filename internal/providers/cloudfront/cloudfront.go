package cloudfront

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

const ClientIPHeaderName = "Cloudfront-Viewer-Address"

var httpClient = &http.Client{Timeout: 10 * time.Second}

func Fetch() ([]string, error) {
	resp, err := httpClient.Get("https://d7uri8nf7uskq.cloudfront.net/tools/list-cloudfront-ips")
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
		return nil, fmt.Errorf("CloudFront list too large")
	}
	return parse(body)
}

func parse(body []byte) ([]string, error) {
	var data map[string][]string
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, err
	}
	global := data["CLOUDFRONT_GLOBAL_IP_LIST"]
	regional := data["CLOUDFRONT_REGIONAL_EDGE_IP_LIST"]
	if len(global) == 0 || len(regional) == 0 {
		return nil, fmt.Errorf("incomplete CloudFront list")
	}
	return append(global, regional...), nil
}
