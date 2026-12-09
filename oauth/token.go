package oauth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
}

// tokenError is an RFC 6749 error response.
type tokenError struct {
	Error       string `json:"error"`
	Description string `json:"error_description,omitempty"`
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, tokenError{"invalid_request", "the body must be a form of at most 64 KB"})
		return
	}
	f := r.PostForm
	// Clients that detect the auth style, such as golang.org/x/oauth2, first
	// send client_id form-encoded in a Basic header (RFC 6749, section 2.3.1).
	// Public clients have no secret, so only the id counts.
	if id, _, ok := r.BasicAuth(); ok && f.Get("client_id") == "" {
		if id, err := url.QueryUnescape(id); err == nil {
			f.Set("client_id", id)
		}
	}
	now := s.now()
	s.mu.Lock()
	var res *tokenResponse
	var fail *tokenError
	switch f.Get("grant_type") {
	case "authorization_code":
		res, fail = s.exchangeCode(now, f)
	case "refresh_token":
		res, fail = s.rotate(now, f)
	default:
		fail = &tokenError{"unsupported_grant_type", "grant_type must be authorization_code or refresh_token"}
	}
	s.prune(now)
	s.mu.Unlock()
	if fail != nil {
		writeJSON(w, http.StatusBadRequest, fail)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// exchangeCode checks a code against its authorization request. The caller
// holds s.mu.
func (s *Server) exchangeCode(now time.Time, f url.Values) (*tokenResponse, *tokenError) {
	c, ok := s.codes[f.Get("code")]
	delete(s.codes, f.Get("code")) // a code works once, whatever the outcome
	switch {
	case !ok || !now.Before(c.expires):
		return nil, &tokenError{"invalid_grant", "unknown, used or expired code"}
	// OAuth 2.1 drops redirect_uri from this request; PKCE binds the code.
	case f.Get("client_id") != c.ClientID || f.Has("redirect_uri") && f.Get("redirect_uri") != c.RedirectURI:
		return nil, &tokenError{"invalid_grant", "client_id or redirect_uri differs from the authorization request"}
	case f.Get("resource") != s.resource:
		return nil, &tokenError{"invalid_target", "resource must be " + s.resource}
	case !validVerifier(f.Get("code_verifier")):
		return nil, &tokenError{"invalid_request", "code_verifier must have 43 to 128 unreserved characters"}
	case !pkceMatches(f.Get("code_verifier"), c.Challenge):
		return nil, &tokenError{"invalid_grant", "code_verifier does not match code_challenge"}
	}
	return s.issue(now, &family{}), nil
}

// rotate swaps a refresh token for new tokens. Reusing a swapped one revokes
// its whole family, unless it comes back within refreshGrace: a client that
// lost the response, or refreshed twice at once, gets the same answer again
// instead of losing the session. The caller holds s.mu.
func (s *Server) rotate(now time.Time, f url.Values) (*tokenResponse, *tokenError) {
	t, ok := s.refresh[f.Get("refresh_token")]
	switch {
	case !ok || !now.Before(t.expires) || t.fam.revoked:
		return nil, &tokenError{"invalid_grant", "unknown, expired or revoked refresh token"}
	case t.next != nil && !now.Before(t.usedAt.Add(refreshGrace)):
		t.fam.revoked = true
		return nil, &tokenError{"invalid_grant", "refresh token already used: every token of this sign-in is revoked"}
	case t.next != nil:
		return t.next, nil
	}
	t.usedAt = now
	t.next = s.issue(now, t.fam)
	return t.next, nil
}

// issue creates an access and a refresh token in fam. The caller holds s.mu.
func (s *Server) issue(now time.Time, fam *family) *tokenResponse {
	access, refresh := rand.Text(), rand.Text()
	s.access[access] = &accessToken{fam: fam, expires: now.Add(accessTTL)}
	s.refresh[refresh] = &refreshToken{fam: fam, expires: now.Add(refreshTTL)}
	return &tokenResponse{
		AccessToken:  access,
		TokenType:    "Bearer",
		ExpiresIn:    int(accessTTL.Seconds()),
		RefreshToken: refresh,
	}
}

const unreserved = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~"

// validVerifier follows RFC 7636, section 4.1. Trim leaves nothing only when
// every character is unreserved.
func validVerifier(v string) bool {
	return len(v) >= 43 && len(v) <= 128 && strings.Trim(v, unreserved) == ""
}

// validChallenge accepts what S256 produces: a SHA-256 hash in base64url.
func validChallenge(c string) bool {
	b, err := base64.RawURLEncoding.DecodeString(c)
	return err == nil && len(b) == sha256.Size
}

func pkceMatches(verifier, challenge string) bool {
	sum := sha256.Sum256([]byte(verifier))
	return subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(challenge)) == 1
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
