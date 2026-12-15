package ipfinder

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/ski-company/traefik-xrealip-fixer/internal/logger"
	"github.com/ski-company/traefik-xrealip-fixer/internal/mmdb"
	"github.com/ski-company/traefik-xrealip-fixer/internal/providers/geolite2"
	"github.com/ski-company/traefik-xrealip-fixer/internal/providers/s3"
)

// The ETag of refresh.json coordinates writers. A crashed pod loses its
// lease after five minutes, even if it never writes the final state.
type geoState struct {
	LeaseUntil  time.Time `json:"leaseUntil"`
	RetryAt     time.Time `json:"retryAt"`
	Checked     time.Time `json:"checked"`
	Modified    time.Time `json:"modified"`
	DatabaseTag string    `json:"databaseTag"`
}

func (g *geoIPCache) saveState(ctx context.Context, state geoState, tag string) (string, error) {
	body, err := json.Marshal(state)
	if err != nil {
		return "", errors.New("invalid GeoLite2 refresh state")
	}
	return g.settings.store.Put(ctx, s3.State, tag, body)
}

func (g *geoIPCache) syncS3() error {
	ctx := g.downloadCtx
	store := g.settings.store
	raw, tag, err := store.Get(ctx, s3.State, "", 4096)
	if err != nil {
		return err
	}
	var state geoState
	if raw != nil && json.Unmarshal(raw, &state) != nil {
		return errors.New("invalid S3 refresh state")
	}

	// Load a warm database even while the owner is waiting for MaxMind.
	data, dbTag, err := store.Get(ctx, s3.Database, g.tag, 128<<20)
	if err != nil {
		return err
	}
	current := state.Modified
	if dbTag == "" || dbTag != state.DatabaseTag {
		current = time.Time{}
	}
	if data != nil {
		reader, openErr := mmdb.Open(data)
		if openErr != nil {
			// Keep the previous reader and repair the damaged object under lease.
			current = time.Time{}
		} else {
			g.install(reader, current, dbTag)
		}
	}
	if delay := time.Until(state.RetryAt); delay > 0 {
		return &geolite2.RateLimitError{RetryAfter: delay}
	}
	if time.Now().Before(state.LeaseUntil) {
		return errors.New("GeoLite2 refresh in progress on another instance")
	}
	if dbTag != "" && dbTag == g.tag && dbTag == state.DatabaseTag && time.Since(state.Checked) < g.refresh.interval {
		return nil
	}

	state.LeaseUntil = time.Now().UTC().Add(5 * time.Minute)
	lease, err := g.saveState(ctx, state, tag)
	if err != nil {
		return err
	}
	work, cancel := context.WithDeadline(ctx, state.LeaseUntil.Add(-30*time.Second))
	defer cancel()
	data, modified, err := geolite2.DownloadCountryDatabase(work, g.settings.source, current)
	if err != nil {
		if limited, ok := err.(*geolite2.RateLimitError); ok {
			state.RetryAt = time.Now().UTC().Add(limited.RetryAfter)
			state.LeaseUntil = time.Time{}
			if _, saveErr := g.saveState(ctx, state, lease); saveErr != nil {
				logger.LogWarn("could not share GeoLite2 retry deadline", "error", saveErr.Error())
			}
		}
		return err
	}
	if data != nil {
		reader, openErr := mmdb.Open(data)
		if openErr != nil {
			return openErr
		}
		dbTag, err = store.Put(work, s3.Database, dbTag, data)
		if err != nil {
			return err
		}
		g.install(reader, modified, dbTag)
	}
	_, err = g.saveState(ctx, geoState{Checked: time.Now().UTC(), Modified: modified, DatabaseTag: dbTag}, lease)
	return err
}
