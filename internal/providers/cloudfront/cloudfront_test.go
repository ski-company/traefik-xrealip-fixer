package cloudfront

import "testing"

func TestIncompleteLists(t *testing.T) {
	for _, body := range []string{`{`, `{"CLOUDFRONT_GLOBAL_IP_LIST":["192.0.2.0/24"]}`, `{"CLOUDFRONT_REGIONAL_EDGE_IP_LIST":["192.0.2.0/24"],"CLOUDFRONT_GLOBAL_IP_LIST":[]}`} {
		if _, err := parse([]byte(body)); err == nil {
			t.Error("accepted incomplete list")
		}
	}
}
