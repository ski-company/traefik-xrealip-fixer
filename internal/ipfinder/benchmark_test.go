package ipfinder

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Reuse the request and install the same headers on every iteration.
func BenchmarkServe(b *testing.B) {
	proxies, err := parseRanges([]string{"192.0.2.0/24"})
	if err != nil {
		b.Fatal(err)
	}
	f := &Ipfinder{directDepth: 1, proxies: proxies, next: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})}
	cidrs := make([]string, 200)
	for i := range cidrs {
		cidrs[i] = fmt.Sprintf("198.51.100.%d/32", i)
	}
	previous, updated := cfn.ranges, cfn.updated
	b.Cleanup(func() { cfn.ranges = previous; cfn.updated = updated })
	if err := cfn.publish(cidrs, time.Now()); err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct{ name, source string }{
		{"direct", "203.0.113.1"}, {"first", "198.51.100.0"}, {"last", "198.51.100.199"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = "192.0.2.1:1234"
			xff := []string{tc.source}
			viewer := []string{"203.0.113.1:12345"}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				r.Header["X-Forwarded-For"] = xff
				if tc.name != "direct" {
					r.Header["Cloudfront-Viewer-Address"] = viewer
				}
				f.ServeHTTP(nil, r)
			}
			if r.Header.Get("X-Real-IP") != "203.0.113.1" {
				b.Fatal(r.Header)
			}
		})
	}
}
