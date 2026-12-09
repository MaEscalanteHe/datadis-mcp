package datadis

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testUser = "00000000T"
	testPass = "not-a-real-password"
)

// fakeDatadis issues tokens "token-1", "token-2", ... and answers the API
// with api, counting login attempts, issued tokens and API calls.
type fakeDatadis struct {
	attempts atomic.Int32
	logins   atomic.Int32
	calls    atomic.Int32
}

func newFake(t *testing.T, api http.HandlerFunc) (*fakeDatadis, *Client) {
	t.Helper()
	return newGatedFake(t, nil, api)
}

// newGatedFake holds every login until gate is closed, when gate is not nil.
func newGatedFake(t *testing.T, gate <-chan struct{}, api http.HandlerFunc) (*fakeDatadis, *Client) {
	t.Helper()
	f := &fakeDatadis{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+loginPath, func(w http.ResponseWriter, r *http.Request) {
		f.attempts.Add(1)
		if gate != nil {
			<-gate
		}
		// PostFormValue ignores the URL, where the password must never go.
		if r.URL.RawQuery != "" || r.PostFormValue("username") != testUser || r.PostFormValue("password") != testPass {
			http.Error(w, "Bad credentials", http.StatusInternalServerError)
			return
		}
		fmt.Fprintf(w, "token-%d", f.logins.Add(1))
	})
	mux.HandleFunc("GET "+apiPath+"{endpoint}", func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		if r.Header.Get("Accept") == "" {
			http.Error(w, "missing Accept header", http.StatusBadRequest)
			return
		}
		api(w, r)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return f, New(srv.URL, testUser, testPass, slog.New(slog.DiscardHandler))
}

func ok(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"ok":true}`) }

// distinct returns query parameters unique to call i, so the client's cache
// does not answer it.
func distinct(i int) url.Values { return url.Values{"call": {strconv.Itoa(i)}} }

// releaseOnCleanup opens gate when the test ends, before the fake server
// closes, so a failing test cannot leave handlers blocked on it. Call it after
// creating the fake; the returned func opens the gate earlier.
func releaseOnCleanup(t *testing.T, gate chan struct{}) (release func()) {
	var once sync.Once
	release = func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release)
	return release
}

// waitFor polls cond for up to two seconds.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); !cond(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in 2s")
		}
	}
}

// onlyToken accepts a single bearer token and answers 401 to any other.
func onlyToken(token string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "expired", http.StatusUnauthorized)
			return
		}
		ok(w, r)
	}
}

func TestLoginSendsCredentialsAsForm(t *testing.T) {
	f, c := newFake(t, ok)
	if _, err := c.Get(context.Background(), "get-supplies-v2", nil); err != nil {
		t.Fatal(err)
	}
	if got := f.logins.Load(); got != 1 {
		t.Fatalf("logins = %d, want 1 (the fake rejects anything but the form credentials)", got)
	}
}

func TestLoginRejectedReturnsDatadisError(t *testing.T) {
	_, c := newFake(t, ok)
	c.password = "wrong"
	_, err := c.Get(context.Background(), "get-supplies-v2", nil)
	var derr *Error
	if !errors.As(err, &derr) || derr.Status != http.StatusInternalServerError {
		t.Fatalf("err = %v, want a 500 Datadis error", err)
	}
}

func TestSequentialCallsShareOneLogin(t *testing.T) {
	var gotQuery url.Values
	f, c := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		onlyToken("token-1")(w, r)
	})
	for _, cups := range []string{"ES0000000000000000XX", "ES0000000000000001XX"} {
		resp, err := c.Get(context.Background(), "get-supplies-v2", url.Values{"cups": {cups}})
		if err != nil {
			t.Fatal(err)
		}
		if string(resp.Body) != `{"ok":true}` || !resp.CachedAt.IsZero() {
			t.Fatalf("response = %+v, want a fresh {\"ok\":true}", resp)
		}
		if gotQuery.Get("cups") != cups {
			t.Fatalf("query = %v, want cups %s", gotQuery, cups)
		}
	}
	if got := f.logins.Load(); got != 1 {
		t.Fatalf("logins = %d, want 1", got)
	}
}

func TestConcurrentCallsShareOneLogin(t *testing.T) {
	// Every call first sees 401 with token-1, so the fake needs exactly two
	// logins however the goroutines interleave.
	f, c := newFake(t, onlyToken("token-2"))
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			if _, err := c.Get(context.Background(), "get-supplies-v2", distinct(i)); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got := f.logins.Load(); got != 2 {
		t.Fatalf("logins = %d, want 2", got)
	}
}

func TestUnauthorizedLogsInAgainAndRetries(t *testing.T) {
	f, c := newFake(t, onlyToken("token-2"))
	if _, err := c.Get(context.Background(), "get-supplies-v2", nil); err != nil {
		t.Fatal(err)
	}
	if l, n := f.logins.Load(), f.calls.Load(); l != 2 || n != 2 {
		t.Fatalf("logins = %d, calls = %d, want 2 and 2", l, n)
	}
}

func TestPersistentUnauthorizedFailsAfterOneRetry(t *testing.T) {
	f, c := newFake(t, onlyToken("never"))
	_, err := c.Get(context.Background(), "get-supplies-v2", nil)
	var derr *Error
	if !errors.As(err, &derr) || derr.Status != http.StatusUnauthorized {
		t.Fatalf("err = %v, want a 401 Datadis error", err)
	}
	if got := f.calls.Load(); got != 2 {
		t.Fatalf("calls = %d, want 2", got)
	}
}

func TestDatadisErrorKeepsStatusAndBody(t *testing.T) {
	_, c := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "fecha no válida", http.StatusBadRequest)
	})
	_, err := c.Get(context.Background(), "get-consumption-data-v2", nil)
	var derr *Error
	if !errors.As(err, &derr) || derr.Status != http.StatusBadRequest || derr.Body != "fecha no válida\n" {
		t.Fatalf("err = %#v, want status 400 with the fake's body", err)
	}
}

func TestFailedLoginIsSharedByConcurrentCalls(t *testing.T) {
	gate := make(chan struct{})
	f, c := newGatedFake(t, gate, ok)
	release := releaseOnCleanup(t, gate)
	c.password = "wrong"
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			var derr *Error
			if _, err := c.Get(context.Background(), "get-supplies-v2", distinct(i)); !errors.As(err, &derr) || derr.Status != http.StatusInternalServerError {
				t.Errorf("err = %v, want the login's 500", err)
			}
		})
	}
	waitFor(t, func() bool { return f.attempts.Load() >= 1 })
	time.Sleep(100 * time.Millisecond) // let the other calls join the attempt in flight
	release()
	wg.Wait()
	if got := f.attempts.Load(); got != 1 {
		t.Fatalf("login attempts = %d, want 1", got)
	}
}

func TestCancelledCallersDoNotWaitForOrAbortTheLogin(t *testing.T) {
	gate := make(chan struct{})
	f, c := newGatedFake(t, gate, ok)
	release := releaseOnCleanup(t, gate)
	calls := 0
	call := func(ctx context.Context) <-chan error {
		calls++
		params := distinct(calls) // so the calls share the login, not the query
		done := make(chan error, 1)
		go func() {
			_, err := c.Get(ctx, "get-supplies-v2", params)
			done <- err
		}()
		return done
	}
	starterCtx, cancelStarter := context.WithCancel(context.Background())
	waiterCtx, cancelWaiter := context.WithCancel(context.Background())
	starter := call(starterCtx) // starts the login
	waitFor(t, func() bool { return f.attempts.Load() >= 1 })
	waiter := call(waiterCtx)
	patient := call(context.Background())
	time.Sleep(100 * time.Millisecond) // let both join the login in flight

	// Cancel the waiter first, so the starter's cancellation cannot free it.
	for _, c := range []struct {
		name   string
		cancel context.CancelFunc
		done   <-chan error
	}{{"waiter", cancelWaiter, waiter}, {"starter", cancelStarter, starter}} {
		c.cancel()
		select {
		case err := <-c.done:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("%s: err = %v, want context.Canceled", c.name, err)
			}
		case <-time.After(time.Second):
			t.Errorf("%s kept waiting for the login after its context ended", c.name)
		}
	}
	release()
	if err := <-patient; err != nil {
		t.Fatalf("patient caller: %v", err)
	}
	if got := f.attempts.Load(); got != 1 {
		t.Fatalf("login attempts = %d, want 1", got)
	}
}

func TestLogsAndErrorsCarryNoSecretsOrPersonalData(t *testing.T) {
	const cups, nif = "ES0000000000000002CD", "22222222J"
	var failing atomic.Bool
	_, c := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		if !failing.Load() {
			ok(w, r)
			return
		}
		// Drop the connection to make the client report a transport error.
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		conn.Close()
	})
	var logs bytes.Buffer
	c.log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	params := url.Values{"cups": {cups}, "authorizedNif": {nif}}
	if _, err := c.Get(context.Background(), "get-supplies-v2", params); err != nil {
		t.Fatal(err)
	}
	failing.Store(true)
	params.Set("measurementType", "0") // a new query, or the cache would answer it
	_, err := c.Get(context.Background(), "get-supplies-v2", params)
	if err == nil {
		t.Fatal("call over a dropped connection succeeded")
	}
	for _, secret := range []string{cups, nif, testUser, testPass, "token-1", "?"} {
		if strings.Contains(logs.String(), secret) {
			t.Errorf("log contains %q:\n%s", secret, logs.String())
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error contains %q: %v", secret, err)
		}
	}
	if !strings.Contains(logs.String(), "path=/api-private/api/get-supplies-v2") {
		t.Errorf("log lacks the request path:\n%s", logs.String())
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhere.Add(1)
	}))
	t.Cleanup(other.Close)
	redirect := func(status int) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, status) }
	}

	// The login: a 307 would re-send the form with the password.
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+loginPath, redirect(http.StatusTemporaryRedirect))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c := New(srv.URL, testUser, testPass, slog.New(slog.DiscardHandler))
	var derr *Error
	if _, err := c.Get(context.Background(), "get-supplies-v2", nil); !errors.As(err, &derr) || derr.Status != http.StatusTemporaryRedirect {
		t.Errorf("login redirect: err = %v, want a 307 Datadis error", err)
	}

	// An API call: a 302 would forward the bearer token.
	_, c = newFake(t, redirect(http.StatusFound))
	if _, err := c.Get(context.Background(), "get-supplies-v2", nil); !errors.As(err, &derr) || derr.Status != http.StatusFound {
		t.Errorf("API redirect: err = %v, want a 302 Datadis error", err)
	}
	if n := elsewhere.Load(); n != 0 {
		t.Fatalf("the redirect target got %d requests", n)
	}
}
