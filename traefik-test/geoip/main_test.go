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
	for _, ip := range []string{"203.0.113.1", "2001:db8::1"} {
		if got := reader.LookupCountryCode(net.ParseIP(ip)); got != "FR" {
			t.Errorf("%s: expected FR, got %q", ip, got)
		}
	}
}
