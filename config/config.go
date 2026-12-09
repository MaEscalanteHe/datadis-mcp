// Package config reads the server settings from the environment.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strings"
)

// Config holds the server settings.
type Config struct {
	Username string // the account NIF
	Password string
	Addr     string
	LogLevel slog.Level
	// PublicURL and OwnerPassword enable OAuth; both are empty without it.
	PublicURL     string // https origin the clients reach the server at
	OwnerPassword string // asked by the sign-in form
}

// Load reads the configuration from the environment.
func Load() (Config, error) {
	c := Config{
		Username: os.Getenv("DATADIS_USERNAME"),
		Password: os.Getenv("DATADIS_PASSWORD"),
		Addr:     getenv("MCP_ADDR", "127.0.0.1:8080"),

		PublicURL:     os.Getenv("MCP_PUBLIC_URL"),
		OwnerPassword: os.Getenv("MCP_OWNER_PASSWORD"),
	}
	if c.Username == "" || c.Password == "" {
		return c, errors.New("DATADIS_USERNAME and DATADIS_PASSWORD are required")
	}
	switch {
	case c.PublicURL == "" && c.OwnerPassword == "":
		if err := checkLoopback(c.Addr); err != nil {
			return c, err
		}
	case c.PublicURL == "" || c.OwnerPassword == "":
		return c, errors.New("MCP_PUBLIC_URL and MCP_OWNER_PASSWORD enable OAuth together: set both or neither")
	default:
		if err := checkPublicURL(c.PublicURL); err != nil {
			return c, err
		}
		// The form answers every attempt without lockout, so length is the
		// defense against brute force.
		if len(c.OwnerPassword) < 20 {
			return c, errors.New("MCP_OWNER_PASSWORD must have at least 20 characters")
		}
	}
	if err := c.LogLevel.UnmarshalText([]byte(getenv("LOG_LEVEL", "info"))); err != nil {
		return c, fmt.Errorf("LOG_LEVEL: %w", err)
	}
	return c, nil
}

// checkLoopback refuses any address reachable from outside the machine: without
// OAuth, anyone reaching the port could read the account's data. Host names are
// refused too, since even "localhost" can resolve to another address.
func checkLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("MCP_ADDR: %w", err)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("MCP_ADDR %q: without OAuth the server only listens on a loopback IP address, such as 127.0.0.1", addr)
	}
	return nil
}

// checkPublicURL accepts only a bare https origin, such as https://mcp.example.com,
// since the OAuth issuer and resource are built by appending paths to it.
func checkPublicURL(s string) error {
	u, err := url.Parse(s)
	// Rebuilding the URL from its host rejects any other scheme, user info,
	// path, query or fragment.
	if err != nil || u.Host == "" || s != "https://"+u.Host {
		return fmt.Errorf("MCP_PUBLIC_URL %q: must be https://<host>, with no path, query or fragment", s)
	}
	if u.Hostname() != u.Host {
		return fmt.Errorf("MCP_PUBLIC_URL %q: must not have a port", s)
	}
	// Claude compares the resource with the URL entered in it, character by
	// character.
	if u.Host != strings.ToLower(u.Host) {
		return fmt.Errorf("MCP_PUBLIC_URL %q: the host must be lowercase", s)
	}
	return nil
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
