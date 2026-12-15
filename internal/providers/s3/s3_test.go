package s3

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// Reference signatures generated with the AWS CLI's botocore S3SigV4Auth.
func TestSign(t *testing.T) {
	cfg := Config{bucket: "test-cache", region: "eu-west-3", access: "TESTKEY", secret: "dummysecret"}
	for _, tc := range []struct{ method, header, value, body, signature string }{
		{"GET", "", "", "", "863c0f923085f84867fd70b55762f17a24092b3733e232e12578cda5968b6462"},
		{"PUT", "If-None-Match", "*", "{}", "6c4c292f4a273f913bd24fc14888d6b690b4bea4c2e180bc05e2d27c31017542"},
		{"PUT", "If-Match", `"abc"`, "{}", "d28d3096f12709e17309c18f2c8da8a0821e676f443e22ad2716cd1b811f3cc3"},
	} {
		r, err := http.NewRequest(tc.method, "https://test-cache.s3.eu-west-3.amazonaws.com/traefik/refresh.json", nil)
		if err != nil {
			t.Fatal(err)
		}
		if tc.header != "" {
			r.Header.Set(tc.header, tc.value)
		}
		cfg.sign(r, []byte(tc.body), time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
		if !strings.HasSuffix(r.Header.Get("Authorization"), "Signature="+tc.signature) {
			t.Errorf("signature mismatch for %s %s", tc.method, tc.header)
		}
	}
}
