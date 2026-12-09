// Command datadis-mcp serves the Datadis private API as MCP tools over
// streamable HTTP at /mcp.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/maescalantehe/datadis-mcp/config"
	"github.com/maescalantehe/datadis-mcp/datadis"
	"github.com/maescalantehe/datadis-mcp/tools"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	serverName    = "datadis-mcp"
	serverVersion = "0.1.0"
)

func main() {
	if err := run(); err != nil {
		slog.Error("datadis-mcp stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
	client := datadis.New(datadis.DefaultBaseURL, cfg.Username, cfg.Password, log)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	mux := http.NewServeMux()
	mux.Handle("/mcp", mcpHandler(client))
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		// Request contexts end with the signal, so open SSE streams close
		// instead of holding Shutdown until its timeout.
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	log.Info("listening", "addr", ln.Addr().String(), "path", "/mcp")

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	stop() // a second signal now kills the process
	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err = srv.Shutdown(shutdownCtx)
	if errors.Is(err, context.DeadlineExceeded) {
		return srv.Close()
	}
	return err
}

func newServer(client *datadis.Client) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: serverName, Version: serverVersion}, nil)
	tools.RegisterTools(server, client)
	return server
}

// mcpHandler is the /mcp endpoint on its own, so authentication can wrap it
// without touching the tools.
func mcpHandler(client *datadis.Client) http.Handler {
	server := newServer(client)
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
}
