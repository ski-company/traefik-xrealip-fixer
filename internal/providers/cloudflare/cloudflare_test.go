package cloudflare

import "testing"

func TestFamilyValidation(t *testing.T) {
	for _, body := range []string{"", "192.0.2.0/24\ninvalid", "192.0.2.0/24\n2001:db8::/32"} {
		if _, err := parse([]byte(body), "v4"); err == nil {
			t.Error("accepted invalid feed")
		}
	}
	if _, err := parse([]byte("2001:db8::/32\n"), "v6"); err != nil {
		t.Fatal(err)
	}
}
