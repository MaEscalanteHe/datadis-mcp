package oauth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

type clientDoc struct {
	ClientID                string   `json:"client_id"`
	RedirectURIs            []string `json:"redirect_uris"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
}

type cachedClient struct {
	doc     *clientDoc
	expires time.Time
}

// authorize checks an authorization request and shows the sign-in form.
// Until client_id and redirect_uri are known good, errors go on a page of
// this server; after that, back to the client.
func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	g := grant{
		ClientID:    q.Get("client_id"),
		RedirectURI: q.Get("redirect_uri"),
		Challenge:   q.Get("code_challenge"),
	}
	doc, err := s.clientDoc(r.Context(), g.ClientID)
	if err != nil {
		s.page(w, http.StatusBadRequest, pageData{Error: "This client is not allowed: " + err.Error()})
		return
	}
	if !slices.ContainsFunc(doc.RedirectURIs, func(u string) bool { return sameRedirect(u, g.RedirectURI) }) {
		s.page(w, http.StatusBadRequest, pageData{Error: "The redirect_uri is not registered for this client."})
		return
	}
	state := q.Get("state")
	switch {
	case len(state) > maxState:
		// The answer goes without the state, which is too long to echo.
		redirect(w, r, g.RedirectURI, "", url.Values{"error": {"invalid_request"}, "error_description": {"state is longer than 1 KB"}})
		return
	case q.Get("response_type") != "code":
		redirect(w, r, g.RedirectURI, state, url.Values{"error": {"unsupported_response_type"}})
		return
	case q.Get("code_challenge_method") != "S256" || !validChallenge(g.Challenge):
		redirect(w, r, g.RedirectURI, state, url.Values{"error": {"invalid_request"}, "error_description": {"PKCE with S256 is required"}})
		return
	case q.Get("resource") != s.resource:
		redirect(w, r, g.RedirectURI, state, url.Values{"error": {"invalid_target"}, "error_description": {"resource must be " + s.resource}})
		return
	}
	sealed := s.seal(pendingAuth{grant: g, State: state, Expires: s.now().Add(pendingTTL)})
	s.page(w, http.StatusOK, formData(sealed, g))
}

func (s *Server) signIn(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	sealed := r.PostFormValue("request")
	hash := sha256.Sum256([]byte(r.PostFormValue("password")))
	now := s.now()
	p, ok := s.open(sealed)
	ok = ok && now.Before(p.Expires)
	match := ok && subtle.ConstantTimeCompare(hash[:], s.passwordHash[:]) == 1

	switch {
	case !ok:
		s.page(w, http.StatusBadRequest, pageData{Error: "This sign-in request has expired or is not valid. Start again from Claude."})
	case !match:
		// The same request goes back in the form, so the owner can try again.
		data := formData(sealed, p.grant)
		data.Error = "Wrong password."
		s.page(w, http.StatusForbidden, data)
	default:
		code := rand.Text()
		s.mu.Lock()
		s.codes[code] = &authCode{grant: p.grant, expires: now.Add(codeTTL)}
		s.mu.Unlock()
		redirect(w, r, p.RedirectURI, p.State, url.Values{"code": {code}})
	}
}

// seal signs p for the sign-in form: base64url(JSON) "." base64url(HMAC).
// Until it expires, a sealed request can be sent again, and every try needs
// the password.
func (s *Server) seal(p pendingAuth) string {
	payload, _ := json.Marshal(p)
	return base64.RawURLEncoding.EncodeToString(payload) + "." + base64.RawURLEncoding.EncodeToString(s.mac(payload))
}

// open returns the request in sealed if this server sealed it.
func (s *Server) open(sealed string) (pendingAuth, bool) {
	var p pendingAuth
	data, sig, _ := strings.Cut(sealed, ".")
	payload, err1 := base64.RawURLEncoding.DecodeString(data)
	got, err2 := base64.RawURLEncoding.DecodeString(sig)
	if err1 != nil || err2 != nil || !hmac.Equal(got, s.mac(payload)) {
		return p, false
	}
	return p, json.Unmarshal(payload, &p) == nil
}

func (s *Server) mac(payload []byte) []byte {
	m := hmac.New(sha256.New, s.sealKey[:])
	m.Write(payload)
	return m.Sum(nil)
}

func redirect(w http.ResponseWriter, r *http.Request, redirectURI, state string, params url.Values) {
	u, _ := url.Parse(redirectURI) // sameRedirect has parsed it already
	q := u.Query()
	maps.Copy(q, params)
	if state != "" {
		q.Set("state", state)
	}
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), http.StatusSeeOther)
}

// sameRedirect reports whether got matches the registered redirect URI:
// exactly, or with any port for http loopback URIs (RFC 8252, section 7.3).
func sameRedirect(registered, got string) bool {
	reg, err1 := url.Parse(registered)
	u, err2 := url.Parse(got)
	switch {
	case err1 != nil || err2 != nil:
		return false
	case registered == got:
		return true
	case u.Scheme != "http" || !slices.Contains([]string{"localhost", "127.0.0.1", "::1"}, u.Hostname()):
		return false
	}
	reg.Host, u.Host = reg.Hostname(), u.Hostname()
	return reg.String() == u.String()
}

func (s *Server) clientDoc(ctx context.Context, clientID string) (*clientDoc, error) {
	u, err := url.Parse(clientID)
	if err != nil || u.Scheme != "https" || u.Host != s.ClientHost {
		return nil, fmt.Errorf("client_id must be an https URL on %s", s.ClientHost)
	}
	now := s.now()
	s.mu.Lock()
	c, ok := s.clients[clientID]
	s.mu.Unlock()
	if ok && now.Before(c.expires) {
		return c.doc, nil
	}

	doc, err := s.fetchClientDoc(ctx, clientID)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.clients[clientID] = cachedClient{doc: doc, expires: now.Add(clientDocTTL)}
	s.mu.Unlock()
	s.log.Info("fetched client metadata", "client_id", clientID)
	return doc, nil
}

// fetchClientDoc downloads and checks a client metadata document. Its errors
// reach the error page, so network details go to the log instead.
func (s *Server) fetchClientDoc(ctx context.Context, clientID string) (*clientDoc, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, clientID, nil)
	if err != nil {
		return nil, errors.New("its client_id is not a valid URL")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := s.HTTPClient.Do(req)
	if err != nil {
		s.log.Warn("fetching client metadata failed", "client_id", clientID, "error", err)
		return nil, errors.New("its metadata could not be fetched")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("its metadata answered with status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		s.log.Warn("reading client metadata failed", "client_id", clientID, "error", err)
		return nil, errors.New("its metadata could not be read")
	}
	if len(body) > maxBody {
		return nil, errors.New("its metadata is larger than 64 KB")
	}
	var doc clientDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, errors.New("its metadata is not valid JSON")
	}
	if doc.ClientID != clientID {
		return nil, errors.New("its metadata names another client_id")
	}
	if doc.TokenEndpointAuthMethod != "none" {
		return nil, errors.New(`its metadata must set token_endpoint_auth_method to "none"`)
	}
	return &doc, nil
}

type pageData struct {
	Error    string
	Request  string // the sealed request; set to show the form
	Client   string // host of the client_id
	Redirect string // host the code goes to
}

func formData(sealed string, g grant) pageData {
	c, _ := url.Parse(g.ClientID)
	r, _ := url.Parse(g.RedirectURI)
	return pageData{Request: sealed, Client: c.Host, Redirect: r.Hostname()}
}

func (s *Server) page(w http.ResponseWriter, status int, data pageData) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "frame-ancestors 'none'")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	pageTmpl.Execute(w, data) // the status is sent, so an error has nowhere to go
}

var pageTmpl = template.Must(template.New("page").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Datadis MCP sign-in</title>
<style>
body { font-family: system-ui, sans-serif; max-width: 30rem; margin: 3rem auto; padding: 0 1rem; line-height: 1.5; }
label, input, button { display: block; width: 100%; box-sizing: border-box; font: inherit; }
input, button { padding: .5rem; margin-top: .25rem; }
button { margin-top: 1rem; }
.error { color: #b00020; }
</style>
</head>
<body>
<h1>Datadis MCP</h1>
{{if .Error}}<p class="error" role="alert">{{.Error}}</p>{{end}}
{{if .Request}}
<p><strong>{{.Client}}</strong> asks to read the Datadis account of this server. After you sign in, the access goes to <strong>{{.Redirect}}</strong>.</p>
<p>Continue only if you have just started connecting from Claude yourself.</p>
<form method="post" action="/authorize">
<input type="hidden" name="request" value="{{.Request}}">
<label for="password">Owner password</label>
<input id="password" name="password" type="password" autocomplete="current-password" required autofocus>
<button type="submit">Sign in</button>
</form>
{{end}}
</body>
</html>
`))
