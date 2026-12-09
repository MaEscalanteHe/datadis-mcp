package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/maescalantehe/datadis-mcp/datadis"
	"github.com/maescalantehe/datadis-mcp/oauth"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// fakeDatadis records the API calls it receives and answers each with an
// indented JSON body naming the endpoint, like Datadis's own indentation, or
// with status 400 for the endpoints in failing.
type fakeDatadis struct {
	mu      sync.Mutex
	calls   []string // endpoint?query
	failing map[string]bool
}

func (f *fakeDatadis) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/nikola-auth/tokens/login" {
		fmt.Fprint(w, "fake-token")
		return
	}
	endpoint := strings.TrimPrefix(r.URL.Path, "/api-private/api/")
	f.mu.Lock()
	f.calls = append(f.calls, endpoint+"?"+r.URL.RawQuery)
	f.mu.Unlock()
	if f.failing[endpoint] {
		http.Error(w, "parámetros incorrectos", http.StatusBadRequest)
		return
	}
	fmt.Fprintf(w, "{\n  \"endpoint\" : %q\n}", endpoint)
}

func (f *fakeDatadis) lastCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func newFake(t *testing.T, failing ...string) (*fakeDatadis, *datadis.Client) {
	t.Helper()
	f := &fakeDatadis{failing: map[string]bool{}}
	for _, e := range failing {
		f.failing[e] = true
	}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, datadis.New(srv.URL, "00000000T", "not-a-real-password", slog.New(slog.DiscardHandler))
}

func connect(t *testing.T, client *datadis.Client) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	if _, err := newServer(client).Connect(ctx, serverTransport, nil); err != nil {
		t.Fatal(err)
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

func text(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if len(res.Content) != 1 {
		t.Fatalf("content = %v, want one item", res.Content)
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content = %T, want text", res.Content[0])
	}
	return tc.Text
}

const (
	cups = "ES0000000000000001AB"
	nif  = "11111111H"
)

// toolCases covers every tool. result is the expected tool text; empty means
// the fake's body for the endpoint, compacted.
var toolCases = []struct {
	tool     string
	args     map[string]any
	endpoint string
	query    url.Values
	result   string
}{
	{"get_supplies", map[string]any{}, "get-supplies-v2", url.Values{}, ""},
	{"get_supplies", map[string]any{"authorizedNif": nif, "distributorCode": "2"}, "get-supplies-v2",
		url.Values{"authorizedNif": {nif}, "distributorCode": {"2"}}, ""},
	{"get_distributors_with_supplies", map[string]any{"authorizedNif": nif}, "get-distributors-with-supplies-v2",
		url.Values{"authorizedNif": {nif}}, ""},
	{"get_contract_detail", map[string]any{"cups": cups, "distributorCode": "2"}, "get-contract-detail-v2",
		url.Values{"cups": {cups}, "distributorCode": {"2"}}, ""},
	{"get_consumption_data", map[string]any{"cups": cups, "distributorCode": "2", "startDate": "2026/01", "endDate": "2026/02",
		"measurementType": "1", "pointType": "5", "authorizedNif": nif}, "get-consumption-data-v2",
		url.Values{"cups": {cups}, "distributorCode": {"2"}, "startDate": {"2026/01"}, "endDate": {"2026/02"},
			"measurementType": {"1"}, "pointType": {"5"}, "authorizedNif": {nif}}, ""},
	{"get_consumption_data", map[string]any{"cups": cups, "distributorCode": "2", "startDate": "2026/01", "endDate": "2026/01",
		"measurementType": "0", "pointType": "5", "firstDay": "2026/01/10", "lastDay": "2026/01/20"}, "get-consumption-data-v2",
		url.Values{"cups": {cups}, "distributorCode": {"2"}, "startDate": {"2026/01"}, "endDate": {"2026/01"},
			"measurementType": {"0"}, "pointType": {"5"}}, ""},
	{"get_consumption_summary", map[string]any{"cups": cups, "distributorCode": "2", "startDate": "2026/01", "endDate": "2026/02",
		"pointType": "5", "granularity": "month"}, "get-consumption-data-v2",
		url.Values{"cups": {cups}, "distributorCode": {"2"}, "startDate": {"2026/01"}, "endDate": {"2026/02"},
			"measurementType": {"0"}, "pointType": {"5"}}, `{"granularity":"month","totals":[]}`},
	{"get_max_power", map[string]any{"cups": cups, "distributorCode": "2", "startDate": "2026/01", "endDate": "2026/01"}, "get-max-power-v2",
		url.Values{"cups": {cups}, "distributorCode": {"2"}, "startDate": {"2026/01"}, "endDate": {"2026/01"}}, ""},
	{"get_reactive_data", map[string]any{"cups": cups, "distributorCode": "2", "startDate": "2025/12", "endDate": "2026/01"}, "get-reactive-data-v2",
		url.Values{"cups": {cups}, "distributorCode": {"2"}, "startDate": {"2025/12"}, "endDate": {"2026/01"}}, ""},
}

func toolNames() map[string]bool {
	names := map[string]bool{}
	for _, c := range toolCases {
		names[c.tool] = true
	}
	return names
}

func TestListToolsReturnsEveryTool(t *testing.T) {
	_, client := newFake(t)
	res, err := connect(t, client).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := toolNames()
	if len(res.Tools) != len(want) {
		t.Fatalf("got %d tools, want %d", len(res.Tools), len(want))
	}
	for _, tool := range res.Tools {
		if !want[tool.Name] {
			t.Errorf("unexpected tool %q", tool.Name)
		}
	}
}

func TestEachToolCallsItsEndpoint(t *testing.T) {
	for _, c := range toolCases {
		t.Run(c.tool, func(t *testing.T) {
			fake, client := newFake(t)
			res, err := connect(t, client).CallTool(context.Background(), &mcp.CallToolParams{Name: c.tool, Arguments: c.args})
			if err != nil {
				t.Fatal(err)
			}
			if res.IsError {
				t.Fatalf("tool error: %s", text(t, res))
			}
			want := c.result
			if want == "" {
				want = fmt.Sprintf(`{"endpoint":%q}`, c.endpoint)
			}
			if got := text(t, res); got != want {
				t.Errorf("result = %s, want %s", got, want)
			}
			calls := fake.lastCalls()
			if want := c.endpoint + "?" + c.query.Encode(); len(calls) != 1 || calls[0] != want {
				t.Errorf("calls = %v, want [%s]", calls, want)
			}
		})
	}
}

func TestDatadisErrorIsAToolError(t *testing.T) {
	_, client := newFake(t, "get-contract-detail-v2")
	res, err := connect(t, client).CallTool(context.Background(), &mcp.CallToolParams{
		Name: "get_contract_detail", Arguments: map[string]any{"cups": cups, "distributorCode": "2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := text(t, res); !res.IsError || !strings.Contains(got, "400") || !strings.Contains(got, "parámetros incorrectos") {
		t.Fatalf("IsError = %v, text = %q, want a tool error with Datadis's status and body", res.IsError, got)
	}
}

func TestInvalidArgumentsNeverReachDatadis(t *testing.T) {
	valid := map[string]any{"cups": cups, "distributorCode": "2", "startDate": "2026/01", "endDate": "2026/02",
		"measurementType": "0", "pointType": "5"}
	for name, change := range map[string]map[string]any{
		"day in date":         {"startDate": "2026/01/15"},
		"month 13":            {"endDate": "2026/13"},
		"dash separator":      {"startDate": "2026-01"},
		"measurement type 2":  {"measurementType": "2"},
		"empty cups":          {"cups": ""},
		"distributor code 9":  {"distributorCode": "9"},
		"point type 6":        {"pointType": "6"},
		"firstDay as a month": {"firstDay": "2026/01"},
		"lastDay 32":          {"lastDay": "2026/01/32"},
		"days reversed":       {"firstDay": "2026/02/10", "lastDay": "2026/02/01"},
		"day after the range": {"firstDay": "2026/03/01"},
		"missing cups":        {"cups": nil},
		"pointType as number": {"pointType": 5},
	} {
		t.Run(name, func(t *testing.T) {
			args := map[string]any{}
			for k, v := range valid {
				args[k] = v
			}
			for k, v := range change {
				if v == nil {
					delete(args, k)
				} else {
					args[k] = v
				}
			}
			fake, client := newFake(t)
			res, err := connect(t, client).CallTool(context.Background(), &mcp.CallToolParams{Name: "get_consumption_data", Arguments: args})
			if err != nil {
				t.Fatal(err)
			}
			if !res.IsError {
				t.Error("call succeeded, want a tool error")
			}
			if calls := fake.lastCalls(); len(calls) != 0 {
				t.Errorf("Datadis got %v", calls)
			}
		})
	}
}

func TestHTTPClientListsTools(t *testing.T) {
	_, client := newFake(t)
	srv := httptest.NewServer(newHandler(client, "", nil, slog.New(slog.DiscardHandler)))
	t.Cleanup(srv.Close)
	ctx := context.Background()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).
		Connect(ctx, &mcp.StreamableClientTransport{Endpoint: srv.URL + "/mcp", DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	res, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := len(toolNames()); len(res.Tools) != want {
		t.Fatalf("got %d tools over HTTP, want %d", len(res.Tools), want)
	}
}

func callTool(t *testing.T, session *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("%s: tool error: %v", name, res.Content)
	}
	return res
}

func cacheNote(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	switch len(res.Content) {
	case 1:
		return ""
	case 2:
		return res.Content[1].(*mcp.TextContent).Text
	}
	t.Fatalf("content = %v, want the answer and at most a cache note", res.Content)
	return ""
}

func TestRepeatedCallIsServedFromCacheWithANote(t *testing.T) {
	fake, client := newFake(t)
	session := connect(t, client)
	args := map[string]any{"cups": cups, "distributorCode": "2", "startDate": "2026/01", "endDate": "2026/01"}
	first := callTool(t, session, "get_max_power", args)
	second := callTool(t, session, "get_max_power", args)
	if note := cacheNote(t, first); note != "" {
		t.Errorf("fresh answer carries a cache note: %q", note)
	}
	if note := cacheNote(t, second); !strings.Contains(note, "server's cache") {
		t.Errorf("repeated answer note = %q, want the cache note", note)
	}
	if a, b := first.Content[0].(*mcp.TextContent).Text, second.Content[0].(*mcp.TextContent).Text; a != b {
		t.Errorf("cached answer %q differs from the first %q", b, a)
	}
	if calls := fake.lastCalls(); len(calls) != 1 {
		t.Errorf("Datadis got %v, want one call", calls)
	}
}

func TestSummaryAndHourlyCurveShareOneQuery(t *testing.T) {
	fake, client := newFake(t)
	session := connect(t, client)
	args := map[string]any{"cups": cups, "distributorCode": "2", "startDate": "2026/01", "endDate": "2026/01", "pointType": "5"}
	args["granularity"] = "day"
	callTool(t, session, "get_consumption_summary", args)
	args["granularity"] = "month"
	callTool(t, session, "get_consumption_summary", args)
	delete(args, "granularity")
	args["measurementType"] = "0"
	if note := cacheNote(t, callTool(t, session, "get_consumption_data", args)); note == "" {
		t.Error("the hourly curve did not come from the cache")
	}
	if calls := fake.lastCalls(); len(calls) != 1 {
		t.Errorf("Datadis got %v, want one call", calls)
	}
}

func TestCurveReadInPartsAsksDatadisOnce(t *testing.T) {
	fake, client := newFake(t)
	session := connect(t, client)
	args := map[string]any{"cups": cups, "distributorCode": "2", "startDate": "2026/01", "endDate": "2026/01",
		"measurementType": "0", "pointType": "5", "lastDay": "2026/01/15"}
	callTool(t, session, "get_consumption_data", args)
	delete(args, "lastDay")
	args["firstDay"] = "2026/01/16"
	if note := cacheNote(t, callTool(t, session, "get_consumption_data", args)); note == "" {
		t.Error("the second part did not come from the cache")
	}
	if calls := fake.lastCalls(); len(calls) != 1 {
		t.Errorf("Datadis got %v, want one call", calls)
	}
}

const (
	publicURL     = "https://mcp.example.com"
	ownerPassword = "made-up-owner-password"
)

var discard = slog.New(slog.DiscardHandler)

func TestOAuthGuardsMCP(t *testing.T) {
	_, client := newFake(t)
	h := newHandler(client, publicURL, oauth.New(publicURL, ownerPassword, discard), discard)
	const challenge = `resource_metadata="` + publicURL + `/.well-known/oauth-protected-resource/mcp"`
	for _, c := range []struct {
		host, token string
		want        int
	}{
		{"mcp.example.com", "", http.StatusUnauthorized},
		{"MCP.example.com:443", "", http.StatusUnauthorized},
		{"mcp.example.com", "made-up-token", http.StatusUnauthorized},
		{"127.0.0.1:8080", "", http.StatusUnauthorized},
		{"localhost:8080", "", http.StatusUnauthorized},
		{"[::1]:8080", "", http.StatusUnauthorized},
		{"[::1]", "", http.StatusUnauthorized},
		{"other.example.com", "", http.StatusForbidden},
		{"192.168.1.5:8080", "", http.StatusForbidden},
	} {
		r := httptest.NewRequest("POST", "/mcp", strings.NewReader("{}"))
		r.Host = c.host
		if c.token != "" {
			r.Header.Set("Authorization", "Bearer "+c.token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("Host %s, token %q: status %d, want %d", c.host, c.token, w.Code, c.want)
		}
		if got := w.Header().Get("WWW-Authenticate"); c.want == http.StatusUnauthorized && !strings.Contains(got, challenge) {
			t.Errorf("Host %s, token %q: WWW-Authenticate = %q, want %s", c.host, c.token, got, challenge)
		}
	}

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/.well-known/oauth-protected-resource/mcp", nil))
	var meta struct {
		Resource             string   `json:"resource"`
		AuthorizationServers []string `json:"authorization_servers"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &meta); err != nil || meta.Resource != publicURL+"/mcp" || len(meta.AuthorizationServers) != 1 || meta.AuthorizationServers[0] != publicURL {
		t.Errorf("protected resource metadata = %s", w.Body)
	}
}

// TestOAuthToolCall connects the SDK's own OAuth client, which finds the
// servers from the 401, signs in through the form and calls a tool. The
// public host is served on loopback, as behind a proxy on the same machine.
func TestOAuthToolCall(t *testing.T) {
	fake, client := newFake(t)
	var docs *httptest.Server
	docs = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"client_id":                  docs.URL + r.URL.Path,
			"redirect_uris":              []string{"http://127.0.0.1/callback"},
			"token_endpoint_auth_method": "none",
		})
	}))
	t.Cleanup(docs.Close)
	as := oauth.New(publicURL, ownerPassword, discard)
	as.ClientHost = strings.TrimPrefix(docs.URL, "https://")
	as.HTTPClient.Transport = docs.Client().Transport
	srv := httptest.NewTLSServer(logRequests(discard, newHandler(client, publicURL, as, discard)))
	t.Cleanup(srv.Close)
	// Requests for the public host reach srv, whose certificate covers *.example.com.
	transport := srv.Client().Transport.(*http.Transport).Clone()
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	httpClient := &http.Client{Transport: transport}

	browser := *httpClient
	browser.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	signIn := func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
		resp, err := browser.Get(args.URL)
		if err != nil {
			return nil, err
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		m := regexp.MustCompile(`name="request" value="([^"]+)"`).FindSubmatch(body)
		if m == nil {
			return nil, fmt.Errorf("no sign-in form: %d %s", resp.StatusCode, body)
		}
		resp, err = browser.PostForm(publicURL+"/authorize", url.Values{"request": {string(m[1])}, "password": {ownerPassword}})
		if err != nil {
			return nil, err
		}
		resp.Body.Close()
		loc, err := url.Parse(resp.Header.Get("Location"))
		if err != nil {
			return nil, err
		}
		return &auth.AuthorizationResult{Code: loc.Query().Get("code"), State: loc.Query().Get("state")}, nil
	}
	oauthClient, err := auth.NewAuthorizationCodeHandler(&auth.AuthorizationCodeHandlerConfig{
		ClientIDMetadataDocumentConfig: &auth.ClientIDMetadataDocumentConfig{URL: docs.URL + "/client"},
		RedirectURL:                    "http://127.0.0.1:53682/callback",
		AuthorizationCodeFetcher:       signIn,
		Client:                         httpClient,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).
		Connect(ctx, &mcp.StreamableClientTransport{Endpoint: publicURL + "/mcp", HTTPClient: httpClient, OAuthHandler: oauthClient}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_supplies", Arguments: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError || len(fake.lastCalls()) != 1 {
		t.Fatalf("tool result %s, Datadis calls %v; want one call", text(t, res), fake.lastCalls())
	}
}

func TestRequestLogLeavesQueryOut(t *testing.T) {
	var buf bytes.Buffer
	h := logRequests(slog.New(slog.NewTextHandler(&buf, nil)), http.NotFoundHandler())
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/callback?code=made-up-code", nil))
	if strings.Contains(buf.String(), "made-up-code") || !strings.Contains(buf.String(), "path=/callback") {
		t.Errorf("request log = %q, want the path without the query", buf.String())
	}
}

func TestLoggedResponsesCanFlush(t *testing.T) {
	rec := &statusRecorder{ResponseWriter: httptest.NewRecorder()}
	if err := http.NewResponseController(rec).Flush(); err != nil {
		t.Fatalf("Flush through statusRecorder: %v", err)
	}
}
