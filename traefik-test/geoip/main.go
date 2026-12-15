// Serve a synthetic Country MMDB over HTTPS on the Docker test network.
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"log"
	"math/big"
	"net/http"
	"os"
	"time"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "health" {
		conn, err := tls.Dial("tcp", "127.0.0.1:8443", &tls.Config{ServerName: "geoip"})
		must(err)
		_ = conn.Close()
		return
	}

	archive := countryArchive()
	cert := certificate()
	server := http.Server{
		Addr:              ":8443",
		TLSConfig:         &tls.Config{Certificates: []tls.Certificate{cert}},
		ReadHeaderTimeout: 5 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/country" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/gzip")
			_, _ = w.Write(archive)
		}),
	}
	log.Fatal(server.ListenAndServeTLS("", ""))
}

// Only the public certificate is shared with Traefik.
func certificate() tls.Certificate {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(err)
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		DNSNames:     []string{"geoip"},
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	must(err)
	must(os.WriteFile("/ca/geoip.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0644))
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func countryArchive() []byte {
	// IPv4 follows 96 zero bits then 24 address bits. The test IPv6
	// addresses start with 001 and take a separate 45-bit branch.
	const ipv4End = 96 + 24
	const nodes = ipv4End + 45
	const record = "\xe1\x47country\xe1\x48iso_code\x42"
	const other = nodes + 16 + len(record) + 2
	var db bytes.Buffer
	for i := 0; i < nodes; i++ {
		child := byte(i + 1)
		if i == ipv4End-1 || i == nodes-1 {
			child = nodes + 16 // First record after the MMDB separator.
		}
		left, right := child, child
		// Separate test visitors (203.x and 2001:db8::) from the static CDN edges.
		if i == 96+4 {
			left = byte(other)
		}
		if i == nodes-1 {
			right = byte(other)
		}
		if i == 2 {
			right = ipv4End
		}
		db.Write([]byte{0, 0, left, 0, 0, right})
	}
	db.Write(make([]byte, 16))
	db.WriteString(record + "FR" + record + "US")
	db.WriteString("\xab\xcd\xefMaxMind.com\xe4\x4ddatabase_type\x50GeoLite2-Country")
	db.WriteString("\x4anode_count\xc1")
	db.WriteByte(nodes)
	db.WriteString("\x4brecord_size\xa1\x18\x4aip_version\xa1\x06")

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	must(tw.WriteHeader(&tar.Header{Name: "GeoLite2-Country.mmdb", Size: int64(db.Len()), Mode: 0644}))
	_, err := tw.Write(db.Bytes())
	must(err)
	must(tw.Close())
	must(gz.Close())
	return buf.Bytes()
}

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
