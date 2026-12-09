package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

const (
	testIssuer   = "https://mcp.example.com"
	testResource = testIssuer + "/mcp"
	testPassword = "correct-horse-battery-staple"
	testVerifier = "a-made-up-code-verifier-with-more-than-43-characters"
	webCallback  = "https://claude.ai/api/mcp/auth_callback"
)

// harness runs a Server whose client metadata documents come from a local TLS
// server, with a clock the test moves by hand.
type harness struct {
	t     *testing.T
	s     *Server
	mux   *http.ServeMux
	clock time.Time
	docs  string // base URL of the document server
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{t: t, clock: time.Now()}
	docs := httptest.NewTLSServer(http.HandlerFunc(h.serveDoc))
	t.Cleanup(docs.Close)
	h.docs = docs.URL
	h.s = New(testIssuer, testPassword, slog.New(slog.DiscardHandler))
	h.s.ClientHost = strings.TrimPrefix(docs.URL, "https://")
	h.s.HTTPClient.Transport = docs.Client().Transport
	h.s.now = func() time.Time { return h.clock }
	h.mux = http.NewServeMux()
	h.s.Register(h.mux)
	return h
}

// serveDoc serves made-up client metadata documents: /code like Claude Code's,
// /web like claude.ai's, and broken ones.
func (h *harness) serveDoc(w http.ResponseWriter, r *http.Request) {
	doc := map[string]any{
		"client_id":                  h.docs + r.URL.Path,
		"redirect_uris":              []string{"http://localhost/callback", "http://127.0.0.1/callback"},
		"token_endpoint_auth_method": "none",
	}
	switch r.URL.Path {
	case "/code":
	case "/web":
		doc["redirect_uris"] = []string{webCallback}
	case "/ipv6":
		doc["redirect_uris"] = []string{"http://[::1]/callback"}
	case "/https-loopback":
		doc["redirect_uris"] = []string{"https://127.0.0.1/callback"}
	case "/other-id":
		doc["client_id"] = h.docs + "/code"
	case "/secret":
		doc["token_endpoint_auth_method"] = "client_secret_basic"
	case "/moved":
		http.Redirect(w, r, "/moved-here", http.StatusFound)
		return
	case "/moved-here":
		doc["client_id"] = h.docs + "/moved" // valid, if the redirect were followed
	case "/error-status":
		w.WriteHeader(http.StatusInternalServerError)
	case "/huge":
		doc["padding"] = strings.Repeat("x", maxBody)
	default:
		http.NotFound(w, r)
		return
	}
	json.NewEncoder(w).Encode(doc)
}

// selfServer serves, at any path, a valid document whose client_id is its own
// URL, so only the checks on the client_id URL can refuse it.
func selfServer(t *testing.T, newServer func(http.Handler) *httptest.Server) *httptest.Server {
	var srv *httptest.Server
	srv = newServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"client_id":                  srv.URL + r.URL.Path,
			"redirect_uris":              []string{"http://127.0.0.1/callback"},
			"token_endpoint_auth_method": "none",
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (h *harness) do(method, target string, form url.Values) *httptest.ResponseRecorder {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	r := httptest.NewRequest(method, target, body)
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	w := httptest.NewRecorder()
	h.mux.ServeHTTP(w, r)
	return w
}

func challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (h *harness) authParams() url.Values {
	return url.Values{
		"response_type":         {"code"},
		"client_id":             {h.docs + "/code"},
		"redirect_uri":          {"http://127.0.0.1:53682/callback"},
		"code_challenge":        {challenge(testVerifier)},
		"code_challenge_method": {"S256"},
		"state":                 {"made-up-state"},
		"resource":              {testResource},
	}
}

var formRequest = regexp.MustCompile(`name="request" value="([^"]+)"`)

func (h *harness) startSignIn(p url.Values) string {
	h.t.Helper()
	w := h.do("GET", "/authorize?"+p.Encode(), nil)
	m := formRequest.FindStringSubmatch(w.Body.String())
	if w.Code != http.StatusOK || m == nil {
		h.t.Fatalf("GET /authorize = %d %s, want the sign-in form", w.Code, w.Body)
	}
	if csp := w.Header().Get("Content-Security-Policy"); csp != "frame-ancestors 'none'" {
		h.t.Errorf("Content-Security-Policy = %q", csp)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		h.t.Errorf("sign-in form Cache-Control = %q, want no-store", cc)
	}
	return m[1]
}

func redirected(t *testing.T, w *httptest.ResponseRecorder, redirectURI string) url.Values {
	t.Helper()
	loc, err := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusSeeOther || err != nil {
		t.Fatalf("status %d, Location %q, want a redirect: %s", w.Code, w.Header().Get("Location"), w.Body)
	}
	if got := strings.TrimSuffix(loc.String(), "?"+loc.RawQuery); got != redirectURI {
		t.Fatalf("redirected to %s, want %s", got, redirectURI)
	}
	return loc.Query()
}

// code signs in with the authorization request p and returns the code.
func (h *harness) code(p url.Values) string {
	h.t.Helper()
	id := h.startSignIn(p)
	q := redirected(h.t, h.do("POST", "/authorize", url.Values{"request": {id}, "password": {testPassword}}), p.Get("redirect_uri"))
	if q.Get("state") != p.Get("state") || q.Get("code") == "" {
		h.t.Fatalf("redirect query = %v, want a code and state %q", q, p.Get("state"))
	}
	return q.Get("code")
}

func (h *harness) exchangeForm(code string) url.Values {
	p := h.authParams()
	return url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {p.Get("redirect_uri")},
		"client_id":     {p.Get("client_id")},
		"code_verifier": {testVerifier},
		"resource":      {testResource},
	}
}

func (h *harness) token(form url.Values) (int, map[string]any) {
	h.t.Helper()
	w := h.do("POST", "/token", form)
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		h.t.Fatalf("POST /token = %d %s: %v", w.Code, w.Body, err)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		h.t.Errorf("POST /token Cache-Control = %q, want no-store", cc)
	}
	return w.Code, body
}

// tokens runs the whole authorization code flow.
func (h *harness) tokens() (access, refresh string) {
	h.t.Helper()
	status, body := h.token(h.exchangeForm(h.code(h.authParams())))
	if status != http.StatusOK {
		h.t.Fatalf("code exchange = %d %v", status, body)
	}
	return body["access_token"].(string), body["refresh_token"].(string)
}

func (h *harness) refreshWith(refresh string) (int, map[string]any) {
	return h.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}})
}

func (h *harness) valid(access string) bool {
	_, err := h.s.Verify(context.Background(), access, nil)
	return err == nil
}

func wantError(t *testing.T, status int, body map[string]any, code string) {
	t.Helper()
	if status != http.StatusBadRequest || body["error"] != code {
		t.Errorf("got %d %v, want 400 %s", status, body, code)
	}
}

func TestMetadata(t *testing.T) {
	h := newHarness(t)
	var meta map[string]any
	if err := json.Unmarshal(h.do("GET", "/.well-known/oauth-authorization-server", nil).Body.Bytes(), &meta); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"issuer":                                testIssuer,
		"authorization_endpoint":                testIssuer + "/authorize",
		"token_endpoint":                        testIssuer + "/token",
		"response_types_supported":              []any{"code"},
		"grant_types_supported":                 []any{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":      []any{"S256"},
		"token_endpoint_auth_methods_supported": []any{"none"},
		"client_id_metadata_document_supported": true,
	}
	if fmt.Sprint(meta) != fmt.Sprint(want) {
		t.Errorf("metadata = %v\nwant       %v", meta, want)
	}
}

func TestFlowAndRefresh(t *testing.T) {
	h := newHarness(t)
	access, refresh := h.tokens()
	info, err := h.s.Verify(context.Background(), access, nil)
	if err != nil || !info.Expiration.Equal(h.clock.Add(accessTTL)) {
		t.Fatalf("Verify = %+v, %v; want an expiration in one hour", info, err)
	}

	h.clock = h.clock.Add(50 * time.Minute)
	status, body := h.refreshWith(refresh)
	if status != http.StatusOK || body["refresh_token"] == refresh || body["token_type"] != "Bearer" || body["expires_in"] != 3600.0 {
		t.Fatalf("refresh = %d %v, want new tokens", status, body)
	}
	if !h.valid(body["access_token"].(string)) {
		t.Error("the refreshed access token is not valid")
	}
}

func TestFormNamesClientAndRedirect(t *testing.T) {
	h := newHarness(t)
	p := h.authParams()
	p.Set("client_id", h.docs+"/web")
	p.Set("redirect_uri", webCallback)
	body := h.do("GET", "/authorize?"+p.Encode(), nil).Body.String()
	for _, want := range []string{
		"<strong>" + h.s.ClientHost + "</strong>",
		"<strong>claude.ai</strong>",
		"Continue only if you have just started connecting from Claude yourself.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the sign-in form lacks %q", want)
		}
	}
}

func TestWrongVerifier(t *testing.T) {
	h := newHarness(t)
	form := h.exchangeForm(h.code(h.authParams()))
	form.Set("code_verifier", "another-made-up-code-verifier-with-more-than-43-chars")
	status, body := h.token(form)
	wantError(t, status, body, "invalid_grant")
	form.Set("code_verifier", testVerifier) // a failed exchange spends the code
	status, body = h.token(form)
	wantError(t, status, body, "invalid_grant")
}

func TestCodeReused(t *testing.T) {
	h := newHarness(t)
	form := h.exchangeForm(h.code(h.authParams()))
	if status, body := h.token(form); status != http.StatusOK {
		t.Fatalf("first exchange = %d %v", status, body)
	}
	status, body := h.token(form)
	wantError(t, status, body, "invalid_grant")
}

func TestCodeExpired(t *testing.T) {
	h := newHarness(t)
	form := h.exchangeForm(h.code(h.authParams()))
	h.clock = h.clock.Add(codeTTL)
	status, body := h.token(form)
	wantError(t, status, body, "invalid_grant")
}

func TestTokenChecksTheRequest(t *testing.T) {
	for field, value := range map[string]string{
		"redirect_uri": "http://127.0.0.1:1234/callback", // the request used another port
		"client_id":    "https://claude.ai/another-client",
		"resource":     "https://other.example.com/mcp",
	} {
		h := newHarness(t)
		form := h.exchangeForm(h.code(h.authParams()))
		form.Set(field, value)
		status, body := h.token(form)
		want := "invalid_grant"
		if field == "resource" {
			want = "invalid_target"
		}
		if status != http.StatusBadRequest || body["error"] != want {
			t.Errorf("token request with %s=%s: got %d %v, want 400 %s", field, value, status, body, want)
		}
	}
	h := newHarness(t)
	form := h.exchangeForm(h.code(h.authParams()))
	form.Del("resource")
	status, body := h.token(form)
	wantError(t, status, body, "invalid_target")

	form = h.exchangeForm(h.code(h.authParams()))
	form.Del("redirect_uri")
	if status, body := h.token(form); status != http.StatusOK {
		t.Errorf("exchange without redirect_uri = %d %v, want tokens", status, body)
	}
}

func TestClientIDInBasicHeader(t *testing.T) {
	h := newHarness(t)
	form := h.exchangeForm(h.code(h.authParams()))
	clientID := form.Get("client_id")
	form.Del("client_id")
	r := httptest.NewRequest("POST", "/token", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.SetBasicAuth(url.QueryEscape(clientID), "")
	w := httptest.NewRecorder()
	h.mux.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Errorf("exchange with client_id in a Basic header = %d %s", w.Code, w.Body)
	}

	form = h.exchangeForm(h.code(h.authParams()))
	r = httptest.NewRequest("POST", "/token", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.SetBasicAuth(url.QueryEscape("https://claude.ai/another-client"), "")
	w = httptest.NewRecorder()
	h.mux.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Errorf("a Basic header overrode the client_id of the form: %d %s", w.Code, w.Body)
	}
}

func TestRedirectURIs(t *testing.T) {
	h := newHarness(t)
	for _, c := range []struct {
		client, redirect string
		ok               bool
	}{
		{"/code", "http://127.0.0.1:53682/callback", true},
		{"/code", "http://localhost:1234/callback", true}, // any loopback port
		{"/code", "http://127.0.0.1/callback", true},
		{"/code", "http://[::1]:1234/callback", false}, // not in the document
		{"/code", "http://127.0.0.1:1234/other", false},
		{"/code", "https://127.0.0.1:1234/callback", false},
		{"/code", "http://192.168.1.5:1234/callback", false},
		{"/ipv6", "http://[::1]:1234/callback", true},
		{"/https-loopback", "https://127.0.0.1/callback", true},
		{"/https-loopback", "https://127.0.0.1:1234/callback", false}, // any port is only for http
		{"/web", webCallback, true},
		{"/web", webCallback + "/", false},
		{"/web", "https://claude.ai:8443/api/mcp/auth_callback", false}, // ports only vary on loopback
		{"/web", "https://example.com/api/mcp/auth_callback", false},
	} {
		p := h.authParams()
		p.Set("client_id", h.docs+c.client)
		p.Set("redirect_uri", c.redirect)
		w := h.do("GET", "/authorize?"+p.Encode(), nil)
		if got := formRequest.MatchString(w.Body.String()); got != c.ok {
			t.Errorf("%s with redirect_uri %s: form shown = %v, want %v (%d)", c.client, c.redirect, got, c.ok, w.Code)
		}
		if !c.ok && (w.Code != http.StatusBadRequest || w.Header().Get("Location") != "") {
			t.Errorf("%s with redirect_uri %s: got %d to %q, want an error page", c.client, c.redirect, w.Code, w.Header().Get("Location"))
		}
	}
}

func TestClientIDChecks(t *testing.T) {
	h := newHarness(t)
	// The test TLS servers share a certificate, so this one is trusted too.
	otherHost := selfServer(t, httptest.NewTLSServer)
	for _, clientID := range []string{
		otherHost.URL + "/code",
		h.docs + "/other-id", // its document names another client_id
		h.docs + "/secret",
		h.docs + "/moved",
		h.docs + "/error-status",
		h.docs + "/huge",
		h.docs + "/missing",
		"",
	} {
		p := h.authParams()
		p.Set("client_id", clientID)
		w := h.do("GET", "/authorize?"+p.Encode(), nil)
		if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" || formRequest.MatchString(w.Body.String()) {
			t.Errorf("client_id %q: got %d to %q, want an error page", clientID, w.Code, w.Header().Get("Location"))
		}
		// The cut-off JSON would not parse anyway, so look for this check's message.
		if strings.HasSuffix(clientID, "/huge") && !strings.Contains(w.Body.String(), "64 KB") {
			t.Errorf("huge document: %s, want the size error", w.Body)
		}
	}
}

func TestClientIDMustBeHTTPS(t *testing.T) {
	h := newHarness(t)
	plain := selfServer(t, httptest.NewServer)
	h.s.ClientHost = strings.TrimPrefix(plain.URL, "http://")
	p := h.authParams()
	p.Set("client_id", plain.URL+"/code")
	if w := h.do("GET", "/authorize?"+p.Encode(), nil); w.Code != http.StatusBadRequest || formRequest.MatchString(w.Body.String()) {
		t.Errorf("http client_id: got %d, want an error page", w.Code)
	}
}

func TestAuthorizeErrorsGoToTheClient(t *testing.T) {
	h := newHarness(t)
	for _, c := range []struct {
		param, value, want string
	}{
		{"resource", "https://other.example.com/mcp", "invalid_target"},
		{"resource", "", "invalid_target"},
		{"code_challenge_method", "plain", "invalid_request"},
		{"code_challenge", "", "invalid_request"},
		{"code_challenge", "not-a-sha256-hash", "invalid_request"},
		{"code_challenge", challenge(testVerifier) + "AAAA", "invalid_request"},
		{"response_type", "token", "unsupported_response_type"},
	} {
		p := h.authParams()
		p.Set(c.param, c.value)
		q := redirected(t, h.do("GET", "/authorize?"+p.Encode(), nil), p.Get("redirect_uri"))
		if q.Get("error") != c.want || q.Get("state") != p.Get("state") {
			t.Errorf("%s=%q: redirect query %v, want error %s and the state", c.param, c.value, q, c.want)
		}
	}
}

func TestLongStateIsRefused(t *testing.T) {
	h := newHarness(t)
	p := h.authParams()
	p.Set("state", strings.Repeat("s", maxState+1))
	q := redirected(t, h.do("GET", "/authorize?"+p.Encode(), nil), p.Get("redirect_uri"))
	if q.Get("error") != "invalid_request" || q.Has("state") {
		t.Errorf("redirect query %v, want invalid_request without the state", q)
	}
	p.Set("state", strings.Repeat("s", maxState))
	h.startSignIn(p)
}

func TestVerifierFormat(t *testing.T) {
	for verifier, ok := range map[string]bool{
		strings.Repeat("a", 43):                                 true,
		strings.Repeat("a", 128):                                true,
		"aA0-._~" + strings.Repeat("b", 36):                     true,
		strings.Repeat("a", 42):                                 false,
		strings.Repeat("a", 129):                                false,
		strings.Repeat("a", 42) + "+":                           false,
		"+" + strings.Repeat("a", 42):                           false,
		strings.Repeat("a", 21) + " " + strings.Repeat("a", 21): false,
	} {
		h := newHarness(t)
		p := h.authParams()
		p.Set("code_challenge", challenge(verifier))
		form := h.exchangeForm(h.code(p))
		form.Set("code_verifier", verifier)
		status, body := h.token(form)
		if got := status == http.StatusOK; got != ok || (!ok && body["error"] != "invalid_request") {
			t.Errorf("verifier %q (%d characters): got %d %v, want ok=%v", verifier, len(verifier), status, body, ok)
		}
	}
}

func TestRotatedRefreshRevokesFamily(t *testing.T) {
	h := newHarness(t)
	access1, refresh1 := h.tokens()
	_, body := h.refreshWith(refresh1)
	access2, refresh2 := body["access_token"].(string), body["refresh_token"].(string)
	otherAccess, otherRefresh := h.tokens()

	h.clock = h.clock.Add(refreshGrace)
	status, body := h.refreshWith(refresh1)
	wantError(t, status, body, "invalid_grant")
	status, body = h.refreshWith(refresh2)
	wantError(t, status, body, "invalid_grant")
	if h.valid(access1) || h.valid(access2) {
		t.Error("an access token of the revoked family is still valid")
	}
	if !h.valid(otherAccess) {
		t.Error("revoking one family revoked another")
	}
	if status, body := h.refreshWith(otherRefresh); status != http.StatusOK {
		t.Errorf("refresh of another family = %d %v", status, body)
	}
}

func TestRefreshRetryWithinGrace(t *testing.T) {
	h := newHarness(t)
	_, refresh := h.tokens()
	_, first := h.refreshWith(refresh)
	swapped := h.clock
	// Claude waits 30 s for an answer before it retries, so a retry right
	// after that, and one at the end of the grace period, both get it again.
	for _, after := range []time.Duration{31 * time.Second, refreshGrace - time.Second} {
		h.clock = swapped.Add(after)
		status, retry := h.refreshWith(refresh)
		if status != http.StatusOK || retry["access_token"] != first["access_token"] || retry["refresh_token"] != first["refresh_token"] {
			t.Fatalf("retry %v after the swap = %d %v, want the first answer %v again", after, status, retry, first)
		}
	}
	if n := len(h.s.refresh); n != 2 {
		t.Errorf("%d refresh tokens in memory after a retry, want 2", n)
	}
	if !h.valid(first["access_token"].(string)) {
		t.Error("the access token from the retried refresh is not valid")
	}
	h.clock = swapped.Add(refreshGrace) // the grace period counts from the first swap
	status, body := h.refreshWith(refresh)
	wantError(t, status, body, "invalid_grant")
}

func TestExpiredTokens(t *testing.T) {
	h := newHarness(t)
	access, refresh := h.tokens()
	h.clock = h.clock.Add(accessTTL)
	if h.valid(access) {
		t.Error("an access token is valid after an hour")
	}
	h.clock = h.clock.Add(refreshTTL)
	status, body := h.refreshWith(refresh)
	wantError(t, status, body, "invalid_grant")
	status, body = h.refreshWith("made-up-refresh-token")
	wantError(t, status, body, "invalid_grant")
	if h.valid("made-up-access-token") {
		t.Error("an unknown access token is valid")
	}
}

func TestSignInErrors(t *testing.T) {
	h := newHarness(t)
	signIn := func(id, password string) *httptest.ResponseRecorder {
		return h.do("POST", "/authorize", url.Values{"request": {id}, "password": {password}})
	}
	if w := signIn("made-up-id", testPassword); w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
		t.Errorf("unknown id: got %d to %q, want an error page", w.Code, w.Header().Get("Location"))
	}

	id := h.startSignIn(h.authParams())
	h.clock = h.clock.Add(pendingTTL)
	if w := signIn(id, testPassword); w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
		t.Errorf("expired id: got %d to %q, want an error page", w.Code, w.Header().Get("Location"))
	}

	id = h.startSignIn(h.authParams())
	w := signIn(id, testPassword+"x")
	if w.Code != http.StatusForbidden || w.Header().Get("Location") != "" || !strings.Contains(w.Body.String(), id) {
		t.Errorf("wrong password: got %d to %q, want the form again", w.Code, w.Header().Get("Location"))
	}
	redirected(t, signIn(id, testPassword), h.authParams().Get("redirect_uri")) // the owner can retry
}

func TestSealedRequest(t *testing.T) {
	h := newHarness(t)
	sealed := h.startSignIn(h.authParams())
	data, sig, _ := strings.Cut(sealed, ".")
	payload, _ := base64.RawURLEncoding.DecodeString(data)
	tampered := strings.Replace(string(payload), "53682", "53683", 1) // another redirect port
	other := New(testIssuer, testPassword, slog.New(slog.DiscardHandler))
	for name, req := range map[string]string{
		"tampered":       base64.RawURLEncoding.EncodeToString([]byte(tampered)) + "." + sig,
		"another server": other.seal(pendingAuth{grant: grant{RedirectURI: "http://127.0.0.1:1/callback"}, Expires: h.clock.Add(pendingTTL)}),
		"no signature":   data,
	} {
		w := h.do("POST", "/authorize", url.Values{"request": {req}, "password": {testPassword}})
		if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
			t.Errorf("%s request: got %d to %q, want an error page", name, w.Code, w.Header().Get("Location"))
		}
	}
}

func TestEmptyStateIsLeftOut(t *testing.T) {
	h := newHarness(t)
	p := h.authParams()
	p.Del("state")
	id := h.startSignIn(p)
	loc := h.do("POST", "/authorize", url.Values{"request": {id}, "password": {testPassword}}).Header().Get("Location")
	if strings.Contains(loc, "state=") {
		t.Errorf("redirect %s carries a state the client never sent", loc)
	}
}

func TestSignInBodyLimit(t *testing.T) {
	h := newHarness(t)
	id := h.startSignIn(h.authParams())
	w := h.do("POST", "/authorize", url.Values{"request": {id}, "password": {testPassword}, "padding": {strings.Repeat("x", maxBody)}})
	if w.Code != http.StatusBadRequest {
		t.Errorf("sign-in with a body over 64 KB = %d, want 400", w.Code)
	}
}

func TestExpiredEntriesArePruned(t *testing.T) {
	h := newHarness(t)
	h.tokens()
	h.code(h.authParams())
	h.clock = h.clock.Add(refreshTTL)
	h.refreshWith("made-up-refresh-token")
	if n := len(h.s.codes) + len(h.s.access) + len(h.s.refresh); n != 0 {
		t.Errorf("%d expired codes and tokens left in memory", n)
	}
}

func TestBodyLimit(t *testing.T) {
	h := newHarness(t)
	status, body := h.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {strings.Repeat("x", maxBody)}})
	wantError(t, status, body, "invalid_request")
}

func TestClientDocCache(t *testing.T) {
	h := newHarness(t)
	h.startSignIn(h.authParams())
	h.s.HTTPClient.Transport = failingTransport{}
	h.startSignIn(h.authParams()) // served from the cache
	h.clock = h.clock.Add(clientDocTTL)
	w := h.do("GET", "/authorize?"+h.authParams().Encode(), nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("after the cache expired: %d, want a new fetch that fails", w.Code)
	}
	if strings.Contains(w.Body.String(), "no network") {
		t.Errorf("the error page shows the network error: %s", w.Body)
	}
}

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, fmt.Errorf("no network in this test")
}
