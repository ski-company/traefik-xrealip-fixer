package ipfinder

import (
	"context"
	"sync"
	"time"

	"github.com/ski-company/traefik-xrealip-fixer/internal/logger"
	"github.com/ski-company/traefik-xrealip-fixer/internal/providers/cloudflare"
	"github.com/ski-company/traefik-xrealip-fixer/internal/providers/cloudfront"
	"github.com/ski-company/traefik-xrealip-fixer/internal/providers/geolite2"
)

type refreshSubscription struct {
	ttl  time.Duration
	auto bool
	stop func() bool
}

type refreshJob struct {
	scheduleMu sync.Mutex
	users      map[*refreshSubscription]struct{}
	wake       chan struct{}

	// Only the source's worker accesses the download state.
	interval    time.Duration
	lastSuccess time.Time
	retryAt     time.Time
	backoff     time.Duration
}

// The second result tells one-shot callers whether to wait for a retry.
func (j *refreshJob) attempt(name string, ttl time.Duration, load func() error) (time.Duration, bool) {
	if delay := time.Until(j.retryAt); delay > 0 {
		return delay, true
	}
	if delay := time.Until(j.lastSuccess.Add(ttl)); delay > 0 {
		return delay, false
	}
	j.interval = ttl
	if err := load(); err != nil {
		if err == context.Canceled {
			return ttl, false
		}
		j.backoff *= 2
		if j.backoff == 0 {
			j.backoff = 5 * time.Second
		}
		if j.backoff > 5*time.Minute {
			j.backoff = 5 * time.Minute
		}
		delay := j.backoff + time.Duration(time.Now().UnixNano()%int64(j.backoff/4))
		if limit, ok := err.(*geolite2.RateLimitError); ok && limit.RetryAfter > delay {
			delay = limit.RetryAfter
		}
		j.retryAt = time.Now().Add(delay)
		logger.LogWarn("refresh failed, retaining last valid data", "source", name, "retry", delay.String(), "error", err.Error())
		return delay, true
	}
	j.backoff = 0
	j.retryAt = time.Time{}
	j.lastSuccess = time.Now()
	logger.LogInfo("refresh complete", "source", name)
	return ttl, false
}

// One worker and retry timer per source, including initial-only downloads.
// Subscription changes never wait for a download.
func (j *refreshJob) start(ctx context.Context, name string, ttl time.Duration, auto bool, load func() error) {
	if ctx.Err() != nil {
		return
	}
	user := &refreshSubscription{ttl: ttl, auto: auto}
	j.scheduleMu.Lock()
	defer j.scheduleMu.Unlock()
	if j.users == nil {
		j.users = make(map[*refreshSubscription]struct{})
	}
	j.users[user] = struct{}{}
	user.stop = context.AfterFunc(ctx, func() {
		j.scheduleMu.Lock()
		delete(j.users, user)
		j.notify()
		j.scheduleMu.Unlock()
	})
	if j.wake == nil {
		j.wake = make(chan struct{}, 1)
		go j.loop(name, load)
	} else {
		j.notify()
	}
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
		for user := range j.users {
			interval := user.ttl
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
		delay, retry := j.attempt(name, ttl, load)
		if !retry {
			// A shorter interval may have joined during the attempt.
			// Recheck it before accepting a cached result for that router.
			j.scheduleMu.Lock()
			removed := false
			for user := range j.users {
				if !user.auto && user.ttl >= ttl {
					user.stop()
					delete(j.users, user)
					removed = true
				}
			}
			j.scheduleMu.Unlock()
			if removed {
				continue
			}
		}
		timer := time.NewTimer(delay)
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
