package mmdb

import (
	"bytes"
	"encoding/binary"
	"net"
	"testing"
)

func testDB(bits, version byte) []byte {
	data := make([]byte, 6+dataSeparatorSize)
	data[2] = 17
	data[5] = 1
	data = append(data, []byte("\xe1\x47country\xe1\x48iso_code\x42FR")...)
	data = append(data, metadataMarker...)
	data = append(data, []byte("\xe4\x4ddatabase_type\x50GeoLite2-Country\x4anode_count\xc4\x00\x00\x00\x01\x4brecord_size\xa1")...)
	data = append(data, bits)
	data = append(data, []byte("\x4aip_version\xa1")...)
	return append(data, version)
}

func TestLookup(t *testing.T) {
	r, err := Open(testDB(24, 4))
	if err != nil {
		t.Fatal(err)
	}
	for ip, want := range map[string]string{"1.2.3.4": "FR", "192.0.2.2": "", "2001:db8::1": ""} {
		if got := r.LookupCountryCode(net.ParseIP(ip)); got != want {
			t.Fatalf("%s got %q", ip, got)
		}
	}
}
func TestCountryValidation(t *testing.T) {
	valid := testDB(24, 4)
	replace := func(from, to string) []byte {
		return bytes.Replace(valid, []byte(from), []byte(to), 1)
	}
	for name, data := range map[string][]byte{
		"missing edition":    replace("database_type", "unknown_field"),
		"wrong edition":      replace("GeoLite2-Country", "GeoLite2-Invalid"),
		"invalid code":       replace("FR", "??"),
		"unreachable record": replace("\x00\x00\x11", "\x00\x00\x01"),
		"out of range":       replace("\x00\x00\x11", "\xff\xff\xff"),
		"cycle":              append(make([]byte, 6), valid[6:]...),
	} {
		if _, err := Open(data); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	right := testDB(24, 4)
	right[2], right[5] = 1, 17
	if _, err := Open(right); err != nil {
		t.Fatal(err)
	}
}

func TestInvalidMetadata(t *testing.T) {
	overflow := testDB(24, 4)
	i := bytes.Index(overflow, []byte("node_count")) + len("node_count") + 1
	binary.BigEndian.PutUint32(overflow[i:], 0x80000001)
	for _, data := range [][]byte{nil, testDB(8, 4), testDB(24, 7), overflow} {
		if _, err := Open(data); err == nil {
			t.Error("accepted invalid metadata")
		}
	}
}

func TestPointerBounds(t *testing.T) {
	for _, data := range [][]byte{{0x20, 0}, {0x20, 2, 0x20, 0}, {0x20, 255}, {0x20}} {
		if decodeCountry(data, 0) != "" || findISOCode(data, 0) != "" {
			t.Error("invalid pointer")
		}
	}
	valid := []byte("\x20\x02\xe1\x48iso_code\x42FR")
	if findISOCode(valid, 0) != "FR" {
		t.Error("valid map pointer rejected")
	}
}

func FuzzReader(f *testing.F) {
	f.Add(testDB(24, 4))
	f.Add([]byte{0x20, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		decodeCountry(data, 0)
		findISOCode(data, 0)
		if r, err := Open(data); err == nil {
			r.LookupCountryCode(net.ParseIP("1.2.3.4"))
			r.LookupCountryCode(net.ParseIP("2001:db8::1"))
		}
	})
}

func TestCountryPriority(t *testing.T) {
	field := func(key, code string) string {
		return string(byte(0x40+len(key))) + key + "\xe1\x48iso_code\x42" + code
	}
	country := field("country", "FR")
	registered := field("registered_country", "US")
	represented := field("represented_country", "JP")
	for data, want := range map[string]string{
		"\xe3" + represented + registered + country:   "FR",
		"\xe3" + registered + country + represented:   "FR",
		"\xe2" + represented + registered:             "US",
		"\xe2" + field("country", "F1") + represented: "JP",
		"\xe1" + field("country", "fr"):               "",
	} {
		if got := decodeCountry([]byte(data), 0); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestReadRecord(t *testing.T) {
	for _, tc := range []struct {
		bits        uint32
		data        []byte
		left, right uint32
	}{
		{24, []byte{1, 2, 3, 4, 5, 6}, 0x010203, 0x040506},
		{28, []byte{1, 2, 3, 0xab, 4, 5, 6}, 0xa010203, 0xb040506},
		{32, []byte{1, 2, 3, 4, 5, 6, 7, 8}, 0x01020304, 0x05060708},
	} {
		r := Reader{data: tc.data, nodeCount: 1, recordBits: tc.bits, nodeBytes: tc.bits / 4}
		for bit, want := range []uint32{tc.left, tc.right} {
			if got := r.readRecord(0, byte(bit)); got != want {
				t.Errorf("%d bits, branch %d: got %#x, want %#x", tc.bits, bit, got, want)
			}
		}
	}
}

func TestScalarPointers(t *testing.T) {
	data := []byte{0x20, 4, 0x20, 7, 0x42, 'F', 'R', 0xa1, 24}
	text, next, err := readString(data, 0)
	if err != nil || text != "FR" || next != 2 {
		t.Fatal(text, next, err)
	}
	number, next, err := readUint32(data, next)
	if err != nil || number != 24 || next != 4 {
		t.Fatal(number, next, err)
	}
	if _, _, err := readString([]byte{0x20, 2, 0x20, 4, 0x41, 'A'}, 0); err == nil {
		t.Fatal("nested pointer accepted")
	}
}
