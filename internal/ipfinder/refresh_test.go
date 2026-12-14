package ipfinder

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"
)

func TestLastKnownGood(t *testing.T) {
	var c rangeCache
	now := time.Now()
	if err := c.publish([]string{"203.0.113.0/24", "198.51.100.0/24", "192.0.2.0/24"}, now); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range [][]string{nil, {"192.0.2.0/24"}, {"192.0.2.0/24", "bad"}, {"0.0.0.0/0"}, {"192.0.2.1/24"}} {
		if err := c.publish(invalid, now.Add(time.Hour)); err == nil {
			t.Fatalf("accepted %v", invalid)
		}
		if !c.updated.Equal(now) || !c.ranges.contains(netip.MustParseAddr("203.0.113.1")) {
			t.Fatal("overwrote the last good copy")
		}
	}
}

func TestBackoff(t *testing.T) {
	var j refreshJob
	calls := 0
	load := func() error { calls++; return errors.New("offline") }
	for i := 0; i < 2; i++ {
		delay := j.attempt("test", 24*time.Hour, load)
		if delay <= 0 || delay > 7*time.Second {
			t.Fatalf("unexpected delay %v", delay)
		}
	}
	if calls != 1 || !j.lastSuccess.IsZero() {
		t.Fatal("failure counted as a refresh or retried immediately")
	}
	j.retryAt = time.Time{}
	j.attempt("test", 24*time.Hour, func() error { return nil })
	if j.backoff != 0 || j.lastSuccess.IsZero() {
		t.Fatal("did not recover")
	}
}

func TestSharedRefresh(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var c rangeCache
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	fetch := func() ([]string, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return []string{"192.0.2.0/24"}, nil
	}
	c.run(ctx, "test", time.Hour, true, fetch)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("worker never started")
	}
	// Register other routers and read the cache while the first fetch blocks.
	for i := 0; i < 20; i++ {
		c.run(ctx, "test", time.Minute, true, fetch)
	}
	c.mu.RLock()
	if !c.updated.IsZero() {
		t.Error("early publication")
	}
	c.mu.RUnlock()
	close(release)
	cancel()
	deadline := time.Now().Add(2 * time.Second)
	for {
		c.refresh.scheduleMu.Lock()
		stopped := c.refresh.wake == nil
		c.refresh.scheduleMu.Unlock()
		if stopped {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("worker did not stop")
		}
		time.Sleep(time.Millisecond)
	}
	if calls.Load() != 1 || c.updated.IsZero() {
		t.Fatal("unexpected number of loads or missing data")
	}
}

func TestRangeIndex(t *testing.T) {
	values := []string{"2001:db8::/32", "2001:db8:1::/48", "192.0.2.0/25", "192.0.2.4/32"}
	for i := 0; i < 100; i++ {
		values = append(values, fmt.Sprintf("198.51.100.%d/32", i))
	}
	ranges, err := parseRanges(values)
	if err != nil {
		t.Fatal(err)
	}
	index := indexRanges(ranges)
	check := func(s string) {
		ip := netip.MustParseAddr(s)
		if index.contains(ip) != contains(ranges, ip) {
			t.Error(s)
		}
	}
	for i := 0; i < 256; i++ {
		check(fmt.Sprintf("192.0.2.%d", i))
		check(fmt.Sprintf("198.51.100.%d", i))
	}
	check("2001:db8:1::1")
	check("2001:db8:2::1")
	check("2001:db9::1")
}
