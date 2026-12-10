// Command datadis-mcp serves the Datadis private API as MCP tools over
// streamable HTTP at /mcp, open on loopback or behind its own OAuth server.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/maescalantehe/datadis-mcp/config"
	"github.com/maescalantehe/datadis-mcp/datadis"
	"github.com/maescalantehe/datadis-mcp/oauth"
	"github.com/maescalantehe/datadis-mcp/tools"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

const serverName = "datadis-mcp"

var serverVersion = "dev" // the Dockerfile sets it from the release tag with -ldflags -X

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
	var as *oauth.Server
	if cfg.PublicURL != "" {
		as = oauth.New(cfg.PublicURL, cfg.OwnerPassword, log)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{
		Handler:           logRequests(log, newHandler(client, cfg.PublicURL, as, log)),
		ReadHeaderTimeout: 10 * time.Second,
		// ReadTimeout bounds slow request bodies and leaves long handlers and
		// SSE responses alone. A WriteTimeout would cut them, so there is none.
		ReadTimeout: 30 * time.Second,
		IdleTimeout: 2 * time.Minute,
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
	log.Info("listening", "addr", ln.Addr().String(), "path", "/mcp", "oauth", as != nil)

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

func mcpHandler(client *datadis.Client, opts *mcp.StreamableHTTPOptions) http.Handler {
	server := newServer(client)
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, opts)
}

// newHandler serves /mcp: open when as is nil, otherwise behind as, whose
// routes it serves too.
func newHandler(client *datadis.Client, publicURL string, as *oauth.Server, log *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	if as == nil {
		mux.Handle("/mcp", mcpHandler(client, nil))
		return mux
	}
	as.Register(mux)
	metadataURL := publicURL + "/.well-known/oauth-protected-resource/mcp"
	mux.Handle("/.well-known/oauth-protected-resource/mcp", auth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{
		Resource:             publicURL + "/mcp",
		AuthorizationServers: []string{publicURL},
	}))
	bearer := auth.RequireBearerToken(as.Verify, &auth.RequireBearerTokenOptions{ResourceMetadataURL: metadataURL})
	// The SDK's DNS rebinding check refuses the public Host when a proxy on
	// the same machine forwards it over loopback, so checkHost replaces it.
	tools := mcpHandler(client, &mcp.StreamableHTTPOptions{DisableLocalhostProtection: true})
	u, _ := url.Parse(publicURL) // config.Load has checked it
	mux.Handle("/mcp", checkHost(u.Hostname(), log, bearer(tools)))
	return mux
}

// checkHost refuses, against DNS rebinding, requests whose Host is neither
// the public host nor a loopback one, whatever interface they arrive on.
func checkHost(public string, log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		host = strings.Trim(host, "[]")
		if !strings.EqualFold(host, public) && !strings.EqualFold(host, "localhost") && !net.ParseIP(host).IsLoopback() {
			log.Warn("refused request for an unknown Host", "host", r.Host)
			http.Error(w, "unknown Host", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// logRequests logs the method, path, Host, status and duration of each
// request. The query stays out: it can carry authorization codes.
func logRequests(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		log.Info("request", "method", r.Method, "path", r.URL.Path, "host", r.Host, "status", rec.status, "duration", time.Since(start))
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

// Unwrap lets http.ResponseController reach Flush, which the SDK uses to
// stream SSE.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }
