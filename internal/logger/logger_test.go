package logger

import (
	"github.com/ski-company/traefik-xrealip-fixer/internal/providers"
	"net/netip"
	"sync"
	"testing"
)

func TestRejectionSampling(t *testing.T) {
	var r Rejections
	peer := netip.MustParseAddr("192.0.2.1")
	r.Record(providers.Cloudflare, "untrusted_edge", peer, peer)
	c := r.counts["cloudflare/untrusted_edge"]
	deadline := c.next
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				r.Record(providers.Cloudflare, "untrusted_edge", peer, peer)
			}
		}()
	}
	wg.Wait()
	r.Record(providers.Cloudfront, "untrusted_edge", peer, peer)
	r.Record(providers.Cloudflare, "invalid_visitor", peer, peer)
	if c.total != 1001 || len(r.counts) != 3 || c.next != deadline {
		t.Fatal("wrong counts or repeated sample")
	}
}
