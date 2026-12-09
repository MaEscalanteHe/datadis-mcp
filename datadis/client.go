// Package datadis is a minimal client for the Datadis private API.
package datadis

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// DefaultBaseURL hosts both the login endpoint and the private API.
const DefaultBaseURL = "https://datadis.es"

const (
	loginPath = "/nikola-auth/tokens/login"
	apiPath   = "/api-private/api/"
	// Generous on purpose: the slowest call measured on 2026-12-09 took 8 s;
	// python-edata uses the same timeout.
	httpTimeout = 3 * time.Minute
)

// Error is a non-200 answer from Datadis. Wrong credentials arrive as a 500
// with a JSON body whose message is "Bad credentials".
type Error struct {
	Status int
	Body   string
}

func (e *Error) Error() string {
	return fmt.Sprintf("datadis: status %d: %s", e.Status, e.Body)
}

// Response is a 200 answer from Datadis.
type Response struct {
	Body []byte
	// CachedAt is when Datadis gave the answer, set only when it comes from
	// the cache.
	CachedAt time.Time
}

// Client logs in once and shares the token across calls, and keeps every
// answer for 24 hours. It is safe for concurrent use.
type Client struct {
	baseURL  string
	username string
	password string
	http     *http.Client
	log      *slog.Logger

	logins singleflight.Group
	mu     sync.Mutex
	token  string

	queries singleflight.Group
	cache   queryCache
}

// New returns a client for the Datadis instance at baseURL.
func New(baseURL, username, password string, log *slog.Logger) *Client {
	return &Client{
		baseURL:  strings.TrimRight(baseURL, "/"),
		username: username,
		password: password,
		http: &http.Client{
			Timeout: httpTimeout,
			// A redirect would replay the password or the token to wherever it
			// points; Datadis does not redirect, so any 3xx comes back as an error.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		log:   log,
		cache: queryCache{now: time.Now, entries: map[string]cacheEntry{}},
	}
}

// Get calls the API endpoint (for example "get-supplies-v2") with params as
// the query string. A query answered in the last 24 hours comes from the
// cache, since Datadis would refuse it with 429. Identical concurrent queries
// share one request, which goes on after its callers give up so that its
// answer still reaches the cache: Datadis counts the query anyway.
func (c *Client) Get(ctx context.Context, endpoint string, params url.Values) (Response, error) {
	key := endpoint + "?" + params.Encode() // Encode sorts the keys
	if resp, ok := c.cached(key, endpoint); ok {
		return resp, nil
	}
	result := c.queries.DoChan(key, func() (any, error) {
		// A flight for this key may have filled the cache and ended between
		// the check above and this one.
		if resp, ok := c.cached(key, endpoint); ok {
			return resp, nil
		}
		body, err := c.fetch(context.WithoutCancel(ctx), endpoint, params)
		if err != nil {
			return Response{}, err
		}
		c.cache.put(key, body)
		return Response{Body: body}, nil
	})
	select {
	case <-ctx.Done():
		return Response{}, ctx.Err()
	case r := <-result:
		if r.Err != nil {
			return Response{}, r.Err
		}
		return r.Val.(Response), nil
	}
}

func (c *Client) cached(key, endpoint string) (Response, bool) {
	e, ok := c.cache.get(key)
	if ok {
		c.log.Info("datadis cache hit", "method", http.MethodGet, "path", apiPath+endpoint)
	}
	return Response{Body: e.body, CachedAt: e.fetched}, ok
}

// fetch asks Datadis for one query. After a 401 it logs in again and retries
// once.
func (c *Client) fetch(ctx context.Context, endpoint string, params url.Values) ([]byte, error) {
	token, err := c.currentToken(ctx, "")
	if err != nil {
		return nil, err
	}
	status, body, err := c.get(ctx, endpoint, params, token)
	if err == nil && status == http.StatusUnauthorized {
		if token, err = c.currentToken(ctx, token); err != nil {
			return nil, err
		}
		status, body, err = c.get(ctx, endpoint, params, token)
	}
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, &Error{Status: status, Body: string(body)}
	}
	return body, nil
}

// currentToken returns the shared token, logging in when there is none or
// when it is still the stale one that Datadis just rejected. Concurrent
// callers share one login attempt and its outcome, failure included, so a
// wrong password costs one attempt and not one per call. A caller stops
// waiting when its ctx ends, but the login goes on for the others.
func (c *Client) currentToken(ctx context.Context, stale string) (string, error) {
	if token := c.storedToken(); token != "" && token != stale {
		return token, nil
	}
	result := c.logins.DoChan("login", func() (any, error) {
		if token := c.storedToken(); token != "" && token != stale {
			return token, nil // a login finished while this one was starting
		}
		// The HTTP client's timeout bounds the login.
		token, err := c.login(context.WithoutCancel(ctx))
		if err != nil {
			return "", err
		}
		c.mu.Lock()
		c.token = token
		c.mu.Unlock()
		return token, nil
	})
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case r := <-result:
		if r.Err != nil {
			return "", r.Err
		}
		return r.Val.(string), nil
	}
}

func (c *Client) storedToken() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.token
}

// login asks Datadis for a token: the bare JWT as text/plain, valid for 24
// hours.
func (c *Client) login(ctx context.Context) (string, error) {
	form := url.Values{"username": {c.username}, "password": {c.password}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+loginPath, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	status, body, err := c.do(req, loginPath)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", &Error{Status: status, Body: string(body)}
	}
	token := strings.TrimSpace(string(body))
	if token == "" {
		return "", errors.New("datadis: login returned an empty token")
	}
	return token, nil
}

func (c *Client) get(ctx context.Context, endpoint string, params url.Values, token string) (int, []byte, error) {
	path := apiPath + endpoint
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path+"?"+params.Encode(), nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	// Without an Accept header Datadis answers 400 ("Parámetro en cabecera requerido").
	req.Header.Set("Accept", "application/json")
	return c.do(req, path)
}

// do sends req and logs it by path only: the query string carries NIFs and
// CUPS, and the form body carries the password.
func (c *Client) do(req *http.Request, path string) (int, []byte, error) {
	start := time.Now()
	resp, err := c.http.Do(req)
	if err != nil {
		// url.Error repeats the full URL, query string included.
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		c.log.Error("datadis request failed", "method", req.Method, "path", path, "duration", time.Since(start), "error", err)
		return 0, nil, fmt.Errorf("datadis: %s %s: %w", req.Method, path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	c.log.Info("datadis request", "method", req.Method, "path", path, "status", resp.StatusCode, "duration", time.Since(start))
	if err != nil {
		return 0, nil, fmt.Errorf("datadis: %s %s: reading body: %w", req.Method, path, err)
	}
	return resp.StatusCode, body, nil
}
