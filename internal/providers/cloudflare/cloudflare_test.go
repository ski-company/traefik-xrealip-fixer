package cloudflare

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

type feedTransport struct{}

func (feedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	body := "192.0.2.0/24\n198.51.100.0/24\n"
	if req.URL.Path == "/ips-v6" {
		body = "2001:db8::/32\n"
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestFetch(t *testing.T) {
	previous := http.DefaultTransport
	http.DefaultTransport = feedTransport{}
	defer func() { http.DefaultTransport = previous }()
	for family, want := range map[string][]string{
		"v4": {"192.0.2.0/24", "198.51.100.0/24"},
		"v6": {"2001:db8::/32"},
	} {
		got, err := Fetch(family)
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("%s: got %v, error %v", family, got, err)
		}
	}
}
