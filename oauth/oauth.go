// Package oauth is the OAuth 2.1 authorization server that protects /mcp.
// Clients identify themselves with Client ID Metadata Documents hosted on
// claude.ai, and the owner signs in with a password. All state lives in
// memory, so after a restart the clients have to connect again.
package oauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
)

const (
	pendingTTL   = 10 * time.Minute
	codeTTL      = 60 * time.Second
	accessTTL    = time.Hour
	refreshTTL   = 30 * 24 * time.Hour
	refreshGrace = 2 * time.Minute // well over the 30 s Claude waits for a refresh
	clientDocTTL = 5 * time.Minute // claude.ai serves its documents with max-age=300
	maxBody      = 64 << 10        // request bodies and client metadata documents
	maxState     = 1 << 10
)

// Server is the authorization server. Mount its routes with Register and check
// access tokens with Verify.
type Server struct {
	// ClientHost is the only host allowed in client_id URLs. New sets it to
	// claude.ai; tests point it at a local server.
	ClientHost string
	// HTTPClient fetches client metadata documents. New gives it a 5 s
	// timeout and makes it stop at redirects.
	HTTPClient *http.Client

	issuer       string
	resource     string
	passwordHash [32]byte
	sealKey      [32]byte // signs the requests the sign-in form carries
	metadata     []byte
	log          *slog.Logger
	now          func() time.Time

	mu      sync.Mutex
	codes   map[string]*authCode
	access  map[string]*accessToken
	refresh map[string]*refreshToken
	clients map[string]cachedClient
}

// grant is what an authorization request asked for, checked again at /token.
type grant struct {
	ClientID    string `json:"client_id"`
	RedirectURI string `json:"redirect_uri"`
	Challenge   string `json:"code_challenge"`
}

// pendingAuth is a checked authorization request waiting for the owner's
// password. The sign-in form carries it sealed, so pending sign-ins take no
// memory and nobody can crowd them out.
type pendingAuth struct {
	grant
	State   string    `json:"state"`
	Expires time.Time `json:"expires"`
}

type authCode struct {
	grant
	expires time.Time
}

// family groups the tokens of one sign-in, so reusing a rotated refresh token
// revokes all of them.
type family struct {
	revoked bool
}

type accessToken struct {
	fam     *family
	expires time.Time
}

type refreshToken struct {
	fam     *family
	expires time.Time
	usedAt  time.Time
	next    *tokenResponse // what the swap answered; nil until then
}

// New returns a server whose issuer is publicURL, an https origin, and whose
// only resource is publicURL/mcp.
func New(publicURL, ownerPassword string, log *slog.Logger) *Server {
	s := &Server{
		ClientHost: "claude.ai",
		HTTPClient: &http.Client{
			Timeout:       5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		issuer:       publicURL,
		resource:     publicURL + "/mcp",
		passwordHash: sha256.Sum256([]byte(ownerPassword)),
		log:          log,
		now:          time.Now,
		codes:        map[string]*authCode{},
		access:       map[string]*accessToken{},
		refresh:      map[string]*refreshToken{},
		clients:      map[string]cachedClient{},
	}
	rand.Read(s.sealKey[:])
	// RFC 8414 metadata with only the fields Claude needs to pick CIMD.
	s.metadata, _ = json.Marshal(map[string]any{
		"issuer":                                publicURL,
		"authorization_endpoint":                publicURL + "/authorize",
		"token_endpoint":                        publicURL + "/token",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"none"},
		"client_id_metadata_document_supported": true,
	})
	return s
}

// Register mounts the authorization server's routes on mux.
func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", s.serveMetadata)
	mux.HandleFunc("GET /authorize", s.authorize)
	mux.HandleFunc("POST /authorize", s.signIn)
	mux.HandleFunc("POST /token", s.token)
}

func (s *Server) serveMetadata(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Write(s.metadata)
}

// Verify is an auth.TokenVerifier that accepts the live access tokens this
// server issued. All of them are for its only resource.
func (s *Server) Verify(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.access[token]
	if !ok || t.fam.revoked || !s.now().Before(t.expires) {
		return nil, auth.ErrInvalidToken
	}
	return &auth.TokenInfo{Expiration: t.expires}, nil
}

// prune drops what has expired. The caller holds s.mu.
func (s *Server) prune(now time.Time) {
	maps.DeleteFunc(s.codes, func(_ string, c *authCode) bool { return !now.Before(c.expires) })
	maps.DeleteFunc(s.access, func(_ string, t *accessToken) bool { return !now.Before(t.expires) })
	maps.DeleteFunc(s.refresh, func(_ string, t *refreshToken) bool { return !now.Before(t.expires) })
}
