package config

import "testing"

func TestCheckLoopback(t *testing.T) {
	for addr, wantOK := range map[string]bool{
		"127.0.0.1:8080":  true,
		"localhost:8080":  false, // a name can resolve anywhere
		"[::1]:8080":      true,
		":8080":           false,
		"0.0.0.0:8080":    false,
		"192.168.1.5:80":  false,
		"example.com:443": false,
		"127.0.0.1":       false, // no port
	} {
		if err := checkLoopback(addr); (err == nil) != wantOK {
			t.Errorf("checkLoopback(%q) = %v, want ok=%v", addr, err, wantOK)
		}
	}
}

func TestLoadRequiresCredentials(t *testing.T) {
	t.Setenv("DATADIS_USERNAME", "00000000T")
	t.Setenv("DATADIS_PASSWORD", "")
	if _, err := Load(); err == nil {
		t.Fatal("Load without DATADIS_PASSWORD succeeded")
	}
}

func TestLoadRefusesNonLoopbackAddr(t *testing.T) {
	t.Setenv("DATADIS_USERNAME", "00000000T")
	t.Setenv("DATADIS_PASSWORD", "not-a-real-password")
	t.Setenv("MCP_ADDR", "0.0.0.0:8080")
	if _, err := Load(); err == nil {
		t.Fatal("Load accepted MCP_ADDR=0.0.0.0:8080")
	}
	t.Setenv("MCP_ADDR", "")
	if c, err := Load(); err != nil || c.Addr != "127.0.0.1:8080" {
		t.Fatalf("Load() = %+v, %v; want the loopback default", c, err)
	}
}
