package main

import (
	"bytes"
	"net"
	"testing"

	"github.com/ski-company/traefik-xrealip-fixer/internal/mmdb"
	"github.com/ski-company/traefik-xrealip-fixer/internal/providers/geolite2"
)

func TestCountryArchive(t *testing.T) {
	data, err := geolite2.ExtractCountryDatabase(bytes.NewReader(countryArchive()))
	if err != nil {
		t.Fatal(err)
	}
	reader, err := mmdb.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	for ip, want := range map[string]string{
		"203.0.113.1": "FR", "2001:db8::1": "FR",
		"192.0.2.10": "US", "198.51.100.20": "US", "2001:db8:1::10": "US",
	} {
		if got := reader.LookupCountryCode(net.ParseIP(ip)); got != want {
			t.Errorf("%s: expected %s, got %q", ip, want, got)
		}
	}
}
