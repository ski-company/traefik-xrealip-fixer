package cloudfront

import (
	"slices"
	"strings"
	"testing"
)

const ipv4 = `"prefixes":[
	{"service":"CLOUDFRONT","ip_prefix":"192.0.2.0/24"},
	{"service":"CLOUDFRONT_ORIGIN_FACING","ip_prefix":"198.51.100.0/24"}]`
const ipv6 = `"ipv6_prefixes":[
	{"service":"AMAZON","ipv6_prefix":"2001:db8:1::/48"},
	{"service":"CLOUDFRONT_ORIGIN_FACING","ipv6_prefix":"2001:db8:2::/48"}]`

func TestOriginRanges(t *testing.T) {
	got, err := parse([]byte("{" + ipv4 + "," + ipv6 + "}"))
	if err != nil || !slices.Equal(got, []string{"198.51.100.0/24", "2001:db8:2::/48"}) {
		t.Fatalf("unexpected origin ranges %v, error %v", got, err)
	}
}

func TestIncompleteLists(t *testing.T) {
	for _, body := range []string{"{", "{}", "{" + ipv4 + "}", "{" + ipv6 + "}", "{" + ipv4 + `,"ipv6_prefixes":[{"service":"AMAZON","ipv6_prefix":"2001:db8::/32"}]}`} {
		if _, err := parse([]byte(body)); err == nil {
			t.Error("accepted incomplete list")
		}
	}
}

func TestWrongAddressFamily(t *testing.T) {
	body := "{" + ipv4 + "," + ipv6 + "}"
	for _, invalid := range []string{
		strings.Replace(body, "198.51.100.0/24", "2001:db8:3::/48", 1),
		strings.Replace(body, "2001:db8:2::/48", "203.0.113.0/24", 1),
	} {
		if got, err := parse([]byte(invalid)); err == nil {
			t.Errorf("accepted origin ranges with wrong address family %v", got)
		}
	}
}
