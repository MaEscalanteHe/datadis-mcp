package oauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"time"
)

// clientDoc is the part of a Client ID Metadata Document this server reads.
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
		clientID:    q.Get("client_id"),
		redirectURI: q.Get("redirect_uri"),
		challenge:   q.Get("code_challenge"),
		resource:    q.Get("resource"),
	}
	doc, err := s.clientDoc(r.Context(), g.clientID)
	if err != nil {
		s.page(w, http.StatusBadRequest, pageData{Error: "This client is not allowed: " + err.Error()})
		return
	}
	if !slices.ContainsFunc(doc.RedirectURIs, func(u string) bool { return sameRedirect(u, g.redirectURI) }) {
		s.page(w, http.StatusBadRequest, pageData{Error: "The redirect_uri is not registered for this client."})
		return
	}
	state := q.Get("state")
	switch {
	case q.Get("response_type") != "code":
		redirect(w, r, g.redirectURI, state, url.Values{"error": {"unsupported_response_type"}})
		return
	case g.challenge == "" || q.Get("code_challenge_method") != "S256":
		redirect(w, r, g.redirectURI, state, url.Values{"error": {"invalid_request"}, "error_description": {"PKCE with S256 is required"}})
		return
	case g.resource != s.resource:
		redirect(w, r, g.redirectURI, state, url.Values{"error": {"invalid_target"}, "error_description": {"resource must be " + s.resource}})
		return
	}

	now := s.now()
	s.mu.Lock()
	s.prune(now)
	full := len(s.pending) >= maxPending
	id := rand.Text()
	if !full {
		s.pending[id] = &pendingAuth{grant: g, state: state, expires: now.Add(pendingTTL)}
	}
	s.mu.Unlock()
	if full {
		s.page(w, http.StatusServiceUnavailable, pageData{Error: "Too many sign-ins in progress. Try again in a few minutes."})
		return
	}
	s.page(w, http.StatusOK, formData(id, g))
}

// signIn checks the owner password and sends the client its code.
func (s *Server) signIn(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	id := r.PostFormValue("id")
	hash := sha256.Sum256([]byte(r.PostFormValue("password")))

	now := s.now()
	s.mu.Lock()
	p, ok := s.pending[id]
	ok = ok && now.Before(p.expires)
	match := ok && subtle.ConstantTimeCompare(hash[:], s.passwordHash[:]) == 1
	var code string
	if match {
		code = rand.Text()
		delete(s.pending, id)
		s.codes[code] = &authCode{grant: p.grant, expires: now.Add(codeTTL)}
	}
	s.mu.Unlock()

	switch {
	case !ok:
		s.page(w, http.StatusBadRequest, pageData{Error: "This sign-in request has expired or does not exist. Start again from Claude."})
	case !match:
		// The request stays pending, so the owner can try again.
		data := formData(id, p.grant)
		data.Error = "Wrong password."
		s.page(w, http.StatusForbidden, data)
	default:
		redirect(w, r, p.redirectURI, p.state, url.Values{"code": {code}})
	}
}

// redirect sends the browser back to the client with params and state.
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

// clientDoc returns the metadata document at the client_id URL, from the
// cache or fetched and checked.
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

func (s *Server) fetchClientDoc(ctx context.Context, clientID string) (*clientDoc, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, clientID, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := s.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetching its metadata: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("its metadata answered with status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, fmt.Errorf("reading its metadata: %w", err)
	}
	if len(body) > maxBody {
		return nil, errors.New("its metadata is larger than 64 KB")
	}
	var doc clientDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("its metadata is not valid JSON: %w", err)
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
	ID       string // set to show the form
	Client   string // host of the client_id
	Redirect string // host the code goes to
}

func formData(id string, g grant) pageData {
	c, _ := url.Parse(g.clientID)
	r, _ := url.Parse(g.redirectURI)
	return pageData{ID: id, Client: c.Host, Redirect: r.Hostname()}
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
{{if .ID}}
<p><strong>{{.Client}}</strong> asks to read the Datadis account of this server. After you sign in, the access goes to <strong>{{.Redirect}}</strong>.</p>
<p>Continue only if you have just started connecting from Claude yourself.</p>
<form method="post" action="/authorize">
<input type="hidden" name="id" value="{{.ID}}">
<label for="password">Owner password</label>
<input id="password" name="password" type="password" autocomplete="current-password" required autofocus>
<button type="submit">Sign in</button>
</form>
{{end}}
</body>
</html>
`))
