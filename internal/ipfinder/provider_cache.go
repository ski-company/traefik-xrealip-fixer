package ipfinder

import (
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/ski-company/traefik-xrealip-fixer/internal/providers"
)

const maxAge = 90 * 24 * time.Hour

type rangeCache struct {
	mu        sync.RWMutex
	ranges    *edgeRanges
	updated   time.Time
	refresh   refreshJob
	started   bool
	openUntil time.Time
}

var cf4, cf6, cfn rangeCache

// A router reload or a retry must never reopen the initial window.
func (c *rangeCache) beginInitialLoad() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.started {
		c.started = true
		c.openUntil = time.Now().Add(10 * time.Second)
	}
}

func (c *rangeCache) load(fetch func() ([]string, error)) error {
	values, err := fetch()
	if err == nil {
		err = c.publish(values, time.Now())
	}
	if err != nil {
		c.mu.Lock()
		c.openUntil = time.Time{}
		c.mu.Unlock()
	}
	return err
}

func parseRanges(values []string) ([]netip.Prefix, error) {
	ranges := make([]netip.Prefix, 0, len(values))
	for _, value := range values {
		n, err := netip.ParsePrefix(strings.TrimSpace(value))
		if err != nil || n != n.Masked() {
			return nil, fmt.Errorf("invalid network %q", value)
		}
		if n.Bits() == 0 || n.Addr().Is4In6() {
			return nil, fmt.Errorf("unrestricted network %q", value)
		}
		ranges = append(ranges, n)
	}
	return ranges, nil
}

// Parse and validate the entire response before replacing the active list.
func (c *rangeCache) publish(values []string, now time.Time) error {
	ranges, err := parseRanges(values)
	if err != nil {
		return err
	}
	if len(ranges) == 0 {
		return fmt.Errorf("empty CDN list")
	}
	for _, network := range ranges {
		if !network.Addr().IsGlobalUnicast() || network.Addr().IsPrivate() {
			return fmt.Errorf("non-public CDN network %s", network)
		}
	}
	index := indexRanges(ranges)
	c.mu.Lock()
	defer c.mu.Unlock()
	// A well-formed but severely truncated feed must not erase a working list.
	if c.ranges != nil && len(ranges)*2 < c.ranges.count {
		return fmt.Errorf("suspicious CDN range count drop from %d to %d", c.ranges.count, len(ranges))
	}
	c.ranges = index
	c.updated = now
	c.openUntil = time.Time{}
	return nil
}

// Use the shortest published prefix per family as a bucket key. Every
// network fits in exactly one bucket, even with overlapping CIDRs.
type edgeRanges struct {
	count          int
	small          []netip.Prefix
	buckets        map[netip.Prefix][]netip.Prefix
	v4Bits, v6Bits int
}

func indexRanges(ranges []netip.Prefix) *edgeRanges {
	r := &edgeRanges{count: len(ranges), v4Bits: 32, v6Bits: 128}
	if len(ranges) < 32 {
		r.small = ranges
		return r
	}
	for _, network := range ranges {
		if network.Addr().Is4() {
			if network.Bits() < r.v4Bits {
				r.v4Bits = network.Bits()
			}
		} else if network.Bits() < r.v6Bits {
			r.v6Bits = network.Bits()
		}
	}
	r.buckets = make(map[netip.Prefix][]netip.Prefix)
	for _, network := range ranges {
		key := r.bucket(network.Addr())
		r.buckets[key] = append(r.buckets[key], network)
	}
	return r
}

func (r *edgeRanges) bucket(ip netip.Addr) netip.Prefix {
	bits := r.v4Bits
	if ip.Is6() {
		bits = r.v6Bits
	}
	key, _ := ip.Prefix(bits)
	return key
}

func (r *edgeRanges) contains(ip netip.Addr) bool {
	if r == nil {
		return false
	}
	if r.small != nil {
		return contains(r.small, ip)
	}
	return contains(r.buckets[r.bucket(ip)], ip)
}

func contains(ranges []netip.Prefix, ip netip.Addr) bool {
	for _, n := range ranges {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

type edgeStatus int

const (
	edgeRejected edgeStatus = iota
	edgeVerified
	edgePending
	edgeUnavailable
)

func (f *Ipfinder) checkEdge(p providers.Provider, ip netip.Addr, now time.Time) edgeStatus {
	if !ip.IsValid() {
		return edgeRejected
	}
	if contains(f.extra[p], ip) {
		return edgeVerified
	}
	cache := &cfn
	if p == providers.Cloudflare {
		cache = &cf4
		if ip.Is6() {
			cache = &cf6
		}
	}
	cache.mu.RLock()
	ranges, updated, openUntil := cache.ranges, cache.updated, cache.openUntil
	cache.mu.RUnlock()
	if updated.IsZero() {
		if !f.denyDuringStartup && now.Before(openUntil) {
			return edgePending
		}
		return edgeUnavailable
	}
	if now.Sub(updated) >= maxAge {
		return edgeUnavailable
	}
	if ranges.contains(ip) {
		return edgeVerified
	}
	return edgeRejected
}
