// Package config reads the server settings from the environment.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
)

// Config holds the server settings.
type Config struct {
	Username string // DATADIS_USERNAME, the account NIF
	Password string // DATADIS_PASSWORD
	Addr     string // MCP_ADDR, default 127.0.0.1:8080
	LogLevel slog.Level
}

// Load reads the configuration from the environment.
func Load() (Config, error) {
	c := Config{
		Username: os.Getenv("DATADIS_USERNAME"),
		Password: os.Getenv("DATADIS_PASSWORD"),
		Addr:     getenv("MCP_ADDR", "127.0.0.1:8080"),
	}
	if c.Username == "" || c.Password == "" {
		return c, errors.New("DATADIS_USERNAME and DATADIS_PASSWORD are required")
	}
	if err := checkLoopback(c.Addr); err != nil {
		return c, err
	}
	if err := c.LogLevel.UnmarshalText([]byte(getenv("LOG_LEVEL", "info"))); err != nil {
		return c, fmt.Errorf("LOG_LEVEL: %w", err)
	}
	return c, nil
}

// checkLoopback refuses any address reachable from outside the machine: the
// server has no authentication yet, so anyone reaching the port could read the
// account's data. Host names are refused too, since even "localhost" can
// resolve to another address.
func checkLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("MCP_ADDR: %w", err)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("MCP_ADDR %q: the server only listens on a loopback IP address, such as 127.0.0.1, until it has authentication", addr)
	}
	return nil
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
