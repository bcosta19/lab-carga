package network

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestValidName(t *testing.T) {
	cases := map[string]bool{
		"lab-carga": true,
		"Lab1":      true,
		"":          false,
		"-lab":      false,
		"lab-":      false,
		"lab carga": false,
		"lab.carga": false,
		"a1234567890123456789012345678901234567890123456789012345678901234": false,
	}
	for name, want := range cases {
		if ValidName(name) != want {
			t.Errorf("ValidName(%q) = %v, want %v", name, !want, want)
		}
	}
}

func TestListensLocalOnly(t *testing.T) {
	cases := map[string]bool{
		"127.0.0.1": true,
		"::1":       true,
		"localhost": true,
		"":          false,
		"0.0.0.0":   false,
		"10.0.0.5":  false,
	}
	for host, want := range cases {
		if listensLocalOnly(host) != want {
			t.Errorf("listensLocalOnly(%q) = %v, want %v", host, !want, want)
		}
	}
}

func TestIsAnnounceableName(t *testing.T) {
	cases := map[string]bool{
		"wlp2s0": true, "enp3s0": true, "eth0": true,
		"docker0": false, "docker_gwbridge": false, "br-3f2a1c": false, "veth9c1d": false,
		"virbr0": false, "cni0": false, "flannel.1": false, "tailscale0": false, "wg0": false,
	}
	for name, want := range cases {
		if got := isAnnounceableName(name); got != want {
			t.Errorf("isAnnounceableName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestIsAnnounceableInterface(t *testing.T) {
	active := net.FlagUp | net.FlagMulticast
	cases := []struct {
		name   string
		flags  net.Flags
		forced string
		want   bool
	}{
		{"wlp2s0", active, "", true},
		{"tailscale0", active, "", false},
		{"lo", net.FlagUp | net.FlagLoopback | net.FlagMulticast, "", false},
		{"wlp2s0", net.FlagMulticast, "", false},
		{"wlp2s0", active, "enp3s0", false},
		{"tailscale0", active, "tailscale0", true},
		{"tailscale0", net.FlagUp, "tailscale0", false},
	}
	for _, c := range cases {
		iface := net.Interface{Name: c.name, Flags: c.flags}
		if got := isAnnounceableInterface(iface, c.forced); got != c.want {
			t.Errorf("isAnnounceableInterface(%q, flags=%v, forced=%q) = %v, want %v", c.name, c.flags, c.forced, got, c.want)
		}
	}
}

func TestSplitAddress(t *testing.T) {
	host, port, err := splitAddress(":8090")
	if err != nil || host != "" || port != 8090 {
		t.Fatalf("splitAddress(:8090) = %q, %d, %v", host, port, err)
	}
	if _, _, err := splitAddress("sem-porta"); err == nil {
		t.Error("address without port should fail")
	}
	if _, _, err := splitAddress(":0"); err == nil {
		t.Error("zero port should fail")
	}
}

func TestAnnounceRejectsInvalidNameAndLoopback(t *testing.T) {
	if _, err := Announce(Announcement{Name: "não vale", Address: ":8090"}); err == nil {
		t.Error("invalid name should fail")
	}
	if _, err := Announce(Announcement{Name: "lab-carga", Address: "127.0.0.1:8090"}); err == nil {
		t.Error("loopback-only listen should fail")
	}
	stop, err := Announce(Announcement{})
	if err != nil {
		t.Fatalf("empty name should not fail: %v", err)
	}
	stop()
}

func TestValidateTLS(t *testing.T) {
	if err := (TLS{}).Validate(); err != nil {
		t.Errorf("without TLS should be valid: %v", err)
	}
	if err := (TLS{Certificate: "a.pem"}).Validate(); err == nil {
		t.Error("certificate without key should fail")
	}

	dir := t.TempDir()
	cert, key := testCertPair(t, dir)
	if err := (TLS{Certificate: cert, Key: key}).Validate(); err != nil {
		t.Errorf("valid pair failed: %v", err)
	}
	if err := (TLS{Certificate: cert, Key: cert}).Validate(); err == nil {
		t.Error("certificate used as key should fail")
	}
}

func testCertPair(t *testing.T, dir string) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "lab-carga.local"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	derKey, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	cert := filepath.Join(dir, "cert.pem")
	keyFile := filepath.Join(dir, "chave.pem")
	if err := os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: derKey}), 0o600); err != nil {
		t.Fatal(err)
	}
	return cert, keyFile
}
