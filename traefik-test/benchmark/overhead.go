// Package benchmark compares k6 route percentiles from the same run.
package benchmark

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
)

type Limits struct {
	P95, P99 float64
}

func FromEnv() (Limits, error) {
	limits := Limits{P95: 10, P99: 25}
	for name, dst := range map[string]*float64{"MAX_OVERHEAD_P95_MS": &limits.P95, "MAX_OVERHEAD_P99_MS": &limits.P99} {
		if raw, ok := os.LookupEnv(name); ok {
			value, err := strconv.ParseFloat(raw, 64)
			if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
				return Limits{}, fmt.Errorf("%s must be a finite non-negative number of milliseconds", name)
			}
			*dst = value
		}
	}
	return limits, nil
}

func (limits Limits) Check(path string, out io.Writer) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var summary struct {
		Metrics map[string]struct {
			P95 *float64 `json:"p(95)"`
			P99 *float64 `json:"p(99)"`
		} `json:"metrics"`
	}
	if err := json.Unmarshal(data, &summary); err != nil {
		return err
	}
	baseline := summary.Metrics["http_req_duration{route:baseline}"]
	exceeded := false
	for _, route := range []string{"plugin", "geoip"} {
		values := summary.Metrics["http_req_duration{route:"+route+"}"]
		for _, stat := range []struct {
			name        string
			base, value *float64
			limit       float64
		}{
			{"p95", baseline.P95, values.P95, limits.P95},
			{"p99", baseline.P99, values.P99, limits.P99},
		} {
			if stat.base == nil || *stat.base < 0 {
				return fmt.Errorf("missing or invalid baseline %s", stat.name)
			}
			if stat.value == nil || *stat.value < 0 {
				return fmt.Errorf("missing or invalid %s %s", route, stat.name)
			}
			delta := *stat.value - *stat.base
			_, _ = fmt.Fprintf(out, "%s %s %.3f ms - baseline %.3f ms = %+.3f ms (limit %.3f ms)\n", route, stat.name, *stat.value, *stat.base, delta, stat.limit)
			if delta > stat.limit {
				exceeded = true
			}
		}
	}
	if exceeded {
		return fmt.Errorf("latency overhead exceeds configured limits")
	}
	return nil
}
