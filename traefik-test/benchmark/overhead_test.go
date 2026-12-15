package benchmark

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
)

func TestOverhead(t *testing.T) {
	const report = `{"metrics":{
 "http_req_duration{route:baseline}":{"p(95)":5,"p(99)":20},
 "http_req_duration{route:plugin}":{"p(95)":7,"p(99)":19,"thresholds":{"p(95)<300":false}},
 "http_req_duration{route:geoip}":{"p(95)":6,"p(99)":24}
 }}`
	path := t.TempDir() + "/summary.json"
	for _, tc := range []struct {
		name    string
		limits  Limits
		data    string
		wantErr string
	}{
		{"at limit", Limits{2, 4}, report, ""},
		{"plugin p95", Limits{1, 4}, report, "exceeds"},
		{"geoip p99", Limits{2, 3}, report, "exceeds"},
		{"missing baseline", Limits{2, 4}, strings.Replace(report, "baseline", "other", 1), "baseline p95"},
		{"null percentile", Limits{2, 4}, strings.Replace(report, "24", "null", 1), "geoip p99"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tc.data), 0600); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			err := tc.limits.Check(path, &out)
			if tc.wantErr == "" {
				if err != nil || !strings.Contains(out.String(), "-1.000 ms") || strings.Count(out.String(), "baseline") != 4 {
					t.Fatalf("%v: %s", err, out.String())
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected %q, got %v", tc.wantErr, err)
			}
		})
	}
	if err := (Limits{}).Check(path+".missing", io.Discard); err == nil {
		t.Fatal("missing summary accepted")
	}
}

func TestFromEnv(t *testing.T) {
	t.Setenv("MAX_OVERHEAD_P95_MS", "0")
	t.Setenv("MAX_OVERHEAD_P99_MS", "2.5")
	if got, err := FromEnv(); err != nil || got != (Limits{0, 2.5}) {
		t.Fatalf("%v %v", got, err)
	}
	for _, value := range []string{"-1", "NaN", "Inf", "2ms", ""} {
		t.Setenv("MAX_OVERHEAD_P95_MS", value)
		if _, err := FromEnv(); err == nil {
			t.Errorf("accepted %q", value)
		}
	}
}
