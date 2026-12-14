package ipfinder

import (
	"context"
	"sync"
	"time"

	"github.com/ski-company/traefik-xrealip-fixer/internal/logger"
	"github.com/ski-company/traefik-xrealip-fixer/internal/providers/cloudflare"
	"github.com/ski-company/traefik-xrealip-fixer/internal/providers/cloudfront"
)

// Only background workers share this lock. Requests read the published data
// under a separate lock and never wait for a download.
type refreshJob struct {
	scheduleMu  sync.Mutex
	users       map[time.Duration]int
	wake        chan struct{}
	mu          sync.Mutex
	lastSuccess time.Time
	retryAt     time.Time
	backoff     time.Duration
}

func (j *refreshJob) attempt(name string, ttl time.Duration, load func() error) time.Duration {
	j.mu.Lock()
	defer j.mu.Unlock()
	if delay := time.Until(j.retryAt); delay > 0 {
		return delay
	}
	if delay := time.Until(j.lastSuccess.Add(ttl)); delay > 0 {
		return delay
	}
	if err := load(); err != nil {
		j.backoff *= 2
		if j.backoff == 0 {
			j.backoff = 5 * time.Second
		}
		if j.backoff > 5*time.Minute {
			j.backoff = 5 * time.Minute
		}
		delay := j.backoff + time.Duration(time.Now().UnixNano()%int64(j.backoff/4))
		j.retryAt = time.Now().Add(delay)
		logger.LogWarn("refresh failed, retaining last valid data", "source", name, "retry", delay.String(), "error", err.Error())
		return delay
	}
	j.backoff = 0
	j.retryAt = time.Time{}
	j.lastSuccess = time.Now()
	logger.LogInfo("refresh complete", "source", name)
	return ttl
}

// One periodic worker per source, regardless of the number of routers.
// Subscription changes never acquire the download lock.
func (j *refreshJob) start(ctx context.Context, name string, ttl time.Duration, auto bool, load func() error) {
	if ctx.Err() != nil {
		return
	}
	if !auto {
		go j.attempt(name, ttl, load)
		return
	}
	j.scheduleMu.Lock()
	if j.users == nil {
		j.users = make(map[time.Duration]int)
	}
	j.users[ttl]++
	if j.wake == nil {
		j.wake = make(chan struct{}, 1)
		go j.loop(name, load)
	} else {
		j.notify()
	}
	j.scheduleMu.Unlock()
	context.AfterFunc(ctx, func() {
		j.scheduleMu.Lock()
		j.users[ttl]--
		if j.users[ttl] == 0 {
			delete(j.users, ttl)
		}
		j.notify()
		j.scheduleMu.Unlock()
	})
}

// Called with scheduleMu held. One pending wake-up covers all changes.
func (j *refreshJob) notify() {
	select {
	case j.wake <- struct{}{}:
	default:
	}
}

func (j *refreshJob) loop(name string, load func() error) {
	for {
		j.scheduleMu.Lock()
		var ttl time.Duration
		for interval := range j.users {
			if ttl == 0 || interval < ttl {
				ttl = interval
			}
		}
		if ttl == 0 {
			j.wake = nil
			j.scheduleMu.Unlock()
			return
		}
		wake := j.wake
		j.scheduleMu.Unlock()
		timer := time.NewTimer(j.attempt(name, ttl, load))
		select {
		case <-wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (c *rangeCache) run(ctx context.Context, name string, ttl time.Duration, auto bool, fetch func() ([]string, error)) {
	if ctx.Err() != nil {
		return
	}
	c.beginInitialLoad()
	c.refresh.start(ctx, name, ttl, auto, func() error { return c.load(fetch) })
}

func startRefresh(ctx context.Context, ttl time.Duration, auto bool, geo *geoIPCache) {
	cf4.run(ctx, "cloudflare-v4", ttl, auto, func() ([]string, error) { return cloudflare.Fetch("v4") })
	cf6.run(ctx, "cloudflare-v6", ttl, auto, func() ([]string, error) { return cloudflare.Fetch("v6") })
	cfn.run(ctx, "cloudfront", ttl, auto, cloudfront.Fetch)
	if geo != nil {
		geo.refresh.start(ctx, "GeoLite2", ttl, auto, geo.load)
	}
}
