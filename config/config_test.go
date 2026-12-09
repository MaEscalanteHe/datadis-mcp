package config

import (
	"strings"
	"testing"
)

func TestCheckLoopback(t *testing.T) {
	for addr, wantOK := range map[string]bool{
		"127.0.0.1:8080":  true,
		"localhost:8080":  false, // a name can resolve anywhere
		"[::1]:8080":      true,
		":8080":           false,
		"0.0.0.0:8080":    false,
		"192.168.1.5:80":  false,
		"example.com:443": false,
		"127.0.0.1":       false,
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

func setOAuthEnv(t *testing.T, publicURL, ownerPassword string) {
	t.Helper()
	t.Setenv("DATADIS_USERNAME", "00000000T")
	t.Setenv("DATADIS_PASSWORD", "not-a-real-password")
	t.Setenv("MCP_PUBLIC_URL", publicURL)
	t.Setenv("MCP_OWNER_PASSWORD", ownerPassword)
}

const ownerPassword = "twenty-characters-ok" // exactly the minimum

func TestLoadOAuthNeedsBothSettings(t *testing.T) {
	// The other checks would also fail on the missing value, so the test
	// looks for the message of this one.
	for _, env := range [][2]string{{"https://mcp.example.com", ""}, {"", ownerPassword}} {
		setOAuthEnv(t, env[0], env[1])
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "both or neither") {
			t.Errorf("Load with MCP_PUBLIC_URL=%q and a %d-character MCP_OWNER_PASSWORD = %v, want the both-or-neither error", env[0], len(env[1]), err)
		}
	}
}

func TestLoadOAuthAllowsAnyAddr(t *testing.T) {
	setOAuthEnv(t, "https://mcp.example.com", ownerPassword)
	t.Setenv("MCP_ADDR", "0.0.0.0:8080")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.PublicURL != "https://mcp.example.com" || c.OwnerPassword != ownerPassword {
		t.Fatalf("Load() = %+v, want the OAuth settings", c)
	}
}

func TestLoadOwnerPasswordLength(t *testing.T) {
	setOAuthEnv(t, "https://mcp.example.com", ownerPassword[1:])
	if _, err := Load(); err == nil {
		t.Error("Load accepted a 19-character MCP_OWNER_PASSWORD")
	}
}

func TestLoadChecksPublicURL(t *testing.T) {
	setOAuthEnv(t, "http://mcp.example.com", ownerPassword)
	if _, err := Load(); err == nil {
		t.Error("Load accepted an http MCP_PUBLIC_URL")
	}
}

func TestCheckPublicURL(t *testing.T) {
	for s, wantOK := range map[string]bool{
		"https://mcp.example.com":      true,
		"http://mcp.example.com":       false,
		"https://mcp.example.com:8443": false,
		"https://mcp.example.com:":     false,
		"https://mcp.example.com/":     false,
		"https://mcp.example.com/mcp":  false,
		"https://mcp.example.com?a=b":  false,
		"https://mcp.example.com#frag": false,
		"https://user@mcp.example.com": false,
		"https://MCP.example.com":      false,
		"https://":                     false,
		"mcp.example.com":              false,
		"":                             false,
	} {
		if err := checkPublicURL(s); (err == nil) != wantOK {
			t.Errorf("checkPublicURL(%q) = %v, want ok=%v", s, err, wantOK)
		}
	}
}
