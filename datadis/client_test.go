package datadis

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
)

const (
	testUser = "00000000T"
	testPass = "not-a-real-password"
)

// fakeDatadis issues tokens "token-1", "token-2", ... and answers the API
// with api, counting logins and API calls.
type fakeDatadis struct {
	logins atomic.Int32
	calls  atomic.Int32
}

func newFake(t *testing.T, api http.HandlerFunc) (*fakeDatadis, *Client) {
	t.Helper()
	f := &fakeDatadis{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+loginPath, func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("username") != testUser || r.FormValue("password") != testPass {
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
	params := url.Values{"cups": {"ES0000000000000000XX"}}
	for range 2 {
		body, err := c.Get(context.Background(), "get-supplies-v2", params)
		if err != nil {
			t.Fatal(err)
		}
		if string(body) != `{"ok":true}` {
			t.Fatalf("body = %q", body)
		}
	}
	if got := f.logins.Load(); got != 1 {
		t.Fatalf("logins = %d, want 1", got)
	}
	if gotQuery.Get("cups") != "ES0000000000000000XX" {
		t.Fatalf("query = %v", gotQuery)
	}
}

func TestConcurrentCallsShareOneLogin(t *testing.T) {
	// Every call first sees 401 with token-1, so the fake needs exactly two
	// logins however the goroutines interleave.
	f, c := newFake(t, onlyToken("token-2"))
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if _, err := c.Get(context.Background(), "get-supplies-v2", nil); err != nil {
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
