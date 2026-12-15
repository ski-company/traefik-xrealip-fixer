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

func TestCloudflareFamilyValidation(t *testing.T) {
	const v4, v6 = "192.0.2.0/24", "2001:db8::/32"
	for _, tc := range []struct {
		bits         int
		valid, other string
	}{{cf4.addrBits, v4, v6}, {cf6.addrBits, v6, v4}} {
		c := rangeCache{addrBits: tc.bits}
		now := time.Now()
		if err := c.publish([]string{tc.valid}, now); err != nil {
			t.Fatal(err)
		}
		original := c.ranges
		for _, invalid := range [][]string{{""}, {tc.other}, {tc.valid, tc.other}, {tc.valid, "invalid"}} {
			if err := c.publish(invalid, now.Add(time.Hour)); err == nil || c.ranges != original || !c.updated.Equal(now) {
				t.Fatalf("invalid feed replaced active ranges: %v", invalid)
			}
		}
	}
}

func TestLastKnownGood(t *testing.T) {
	var c rangeCache
	now := time.Now()
	if err := c.publish([]string{"203.0.113.0/24", "198.51.100.0/24", "192.0.2.0/24"}, now); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range [][]string{nil, {"10.0.0.0/8"}, {"192.0.2.0/24", "bad"}, {"0.0.0.0/0"}, {"192.0.2.1/24"}} {
		if err := c.publish(invalid, now.Add(time.Hour)); err == nil {
			t.Fatalf("accepted %v", invalid)
		}
		if !c.updated.Equal(now) || !c.ranges.contains(netip.MustParseAddr("203.0.113.1")) {
			t.Fatal("overwrote the last good copy")
		}
	}
}

func TestSmallerListReplacesCacheImmediately(t *testing.T) {
	var c rangeCache
	now := time.Now()
	if err := c.publish([]string{"203.0.113.0/24", "198.51.100.0/24", "192.0.2.0/24"}, now); err != nil {
		t.Fatal(err)
	}
	if err := c.publish([]string{"192.0.2.0/24"}, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if !c.updated.Equal(now.Add(time.Hour)) || !c.ranges.contains(netip.MustParseAddr("192.0.2.1")) || c.ranges.contains(netip.MustParseAddr("203.0.113.1")) {
		t.Fatal("smaller list did not replace the previous ranges")
	}
}

func TestBackoff(t *testing.T) {
	var j refreshJob
	calls := 0
	load := func() error { calls++; return errors.New("offline") }
	for i := 0; i < 2; i++ {
		delay, retry := j.attempt("test", 24*time.Hour, load)
		if !retry || delay <= 0 || delay > 7*time.Second {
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

func TestInitialRetryWithoutAutoRefresh(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var c rangeCache
	var calls atomic.Int32
	started := make(chan struct{})
	fetch := func() ([]string, error) {
		if calls.Add(1) == 1 {
			close(started)
			return nil, errors.New("offline")
		}
		return []string{"192.0.2.0/24"}, nil
	}
	// Seed a short backoff so the test exercises the real timer without a 5s wait.
	c.refresh.backoff = 10 * time.Millisecond
	c.run(ctx, "test", 50*time.Millisecond, false, fetch)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("initial load never started")
	}
	deadline := time.Now().Add(time.Second)
	for {
		c.mu.RLock()
		ready := !c.updated.IsZero()
		c.mu.RUnlock()
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("failed initial load was not retried")
		}
		time.Sleep(time.Millisecond)
	}
	waitForSubscriptions(t, &c.refresh, 0)
	if n := calls.Load(); n != 2 {
		t.Fatalf("expected one failure and one success, got %d calls", n)
	}
}

func TestInitialRetryCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var j refreshJob
	j.start(ctx, "test", time.Hour, false, func() error {
		cancel()
		return errors.New("offline")
	})
	waitForSubscriptions(t, &j, 0)
}

func waitForSubscriptions(t *testing.T, j *refreshJob, want int) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		j.scheduleMu.Lock()
		n, running := len(j.users), j.wake != nil
		j.scheduleMu.Unlock()
		if n == want && running == (want > 0) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("got %d subscriptions, worker running=%t, want %d", n, running, want)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestSharedInitialRetry(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first, cancelFirst := context.WithCancel(ctx)
	var j refreshJob
	j.backoff = 10 * time.Millisecond
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	load := func() error {
		if calls.Add(1) == 1 {
			close(started)
			<-release
			return errors.New("offline")
		}
		return nil
	}
	j.start(first, "test", time.Minute, false, load)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("initial load never started")
	}
	for i := 0; i < 20; i++ {
		j.start(ctx, "test", time.Minute, false, load)
	}
	j.start(ctx, "test", time.Hour, true, load)
	cancelFirst()
	waitForSubscriptions(t, &j, 21)
	close(release)
	waitForSubscriptions(t, &j, 1)
	if calls.Load() != 2 {
		t.Fatalf("expected one failure and one shared retry, got %d calls", calls.Load())
	}
	cancel()
	waitForSubscriptions(t, &j, 0)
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
	waitForSubscriptions(t, &c.refresh, 0)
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
