package ipfinder

import (
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/ski-company/traefik-xrealip-fixer/internal/providers"
)

const maxAge = 90 * 24 * time.Hour

type rangeCache struct {
	mu        sync.RWMutex
	ranges    []*net.IPNet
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

func parseRanges(values []string) ([]*net.IPNet, error) {
	ranges := make([]*net.IPNet, 0, len(values))
	for _, value := range values {
		ip, n, err := net.ParseCIDR(strings.TrimSpace(value))
		if err != nil || !ip.Equal(n.IP) {
			return nil, fmt.Errorf("invalid network %q", value)
		}
		ones, bits := n.Mask.Size()
		if ones == 0 || (bits == 128 && ip.To4() != nil) {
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
		if !network.IP.IsGlobalUnicast() || network.IP.IsPrivate() {
			return fmt.Errorf("non-public CDN network %s", network)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// A well-formed but severely truncated feed must not erase a working list.
	if len(ranges)*2 < len(c.ranges) {
		return fmt.Errorf("suspicious CDN range count drop from %d to %d", len(c.ranges), len(ranges))
	}
	c.ranges = ranges
	c.updated = now
	c.openUntil = time.Time{}
	return nil
}

func contains(ranges []*net.IPNet, ip net.IP) bool {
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

func (f *Ipfinder) checkEdge(p providers.Provider, ip net.IP, now time.Time) edgeStatus {
	if ip == nil {
		return edgeRejected
	}
	if contains(f.extra[p], ip) {
		return edgeVerified
	}
	cache := &cfn
	if p == providers.Cloudflare {
		cache = &cf4
		if ip.To4() == nil {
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
	if contains(ranges, ip) {
		return edgeVerified
	}
	return edgeRejected
}
