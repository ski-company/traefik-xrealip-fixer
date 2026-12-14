package logger

import (
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ski-company/traefik-xrealip-fixer/internal/providers"
)

const pluginName = "traefik-xrealip-fixer"

func LogInfo(msg string, kv ...string) {
	logKV("INF", msg, kv...)
}
func LogWarn(msg string, kv ...string) {
	logKV("WRN", msg, kv...)
}

// Internal formatter: Traefik-like "TIMESTAMP LEVEL message k=v ... module=... plugin=..."
func logKV(level, msg string, kv ...string) {
	ts := time.Now().Format("2006-01-02T15:04:05-07:00")

	var pairs []string
	for i := 0; i+1 < len(kv); i += 2 {
		k := strings.TrimSpace(kv[i])
		v := strings.TrimSpace(kv[i+1])
		if k == "" {
			continue
		}
		v = strings.ReplaceAll(v, "\n", "")
		v = strings.ReplaceAll(v, "\r", "")
		pairs = append(pairs, fmt.Sprintf("%s=%s", k, v))
	}
	pairs = append(pairs, "plugin="+pluginName)

	_, _ = fmt.Fprintf(os.Stdout, "%s %s %s %s\n", ts, level, msg, strings.Join(pairs, " "))
}

// Rejections counts every failure but writes at most once per 30 seconds
// per middleware, provider and reason. Only internal constants form keys.
type Rejections struct {
	Middleware string
	Debug      bool
	mu         sync.Mutex
	counts     map[string]*counter
}
type counter struct {
	total uint64
	next  time.Time
}

func (r *Rejections) Record(p providers.Provider, reason string, peer, edge netip.Addr) {
	key := string(p) + "/" + reason
	now := time.Now()
	r.mu.Lock()
	if r.counts == nil {
		r.counts = make(map[string]*counter)
	}
	c := r.counts[key]
	if c == nil {
		c = &counter{}
		r.counts[key] = c
	}
	c.total++
	if now.Before(c.next) {
		r.mu.Unlock()
		return
	}
	c.next = now.Add(30 * time.Second)
	total := c.total
	r.mu.Unlock()
	fields := []string{"middleware", r.Middleware, "provider", string(p), "reason", reason, "total", strconv.FormatUint(total, 10)}
	if r.Debug {
		fields = append(fields, "peer", peer.String(), "edge", edge.String())
	}
	LogWarn("request rejected", fields...)
}
