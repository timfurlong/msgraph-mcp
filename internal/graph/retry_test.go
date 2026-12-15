package graph_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/timfurlong/msgraph-mcp/internal/graph"
	"github.com/timfurlong/msgraph-mcp/internal/graphtest"
)

// dropping accepts each request, then closes the connection without a reply,
// as when a laptop sleeps after Graph has already acted on a POST.
func dropping(t *testing.T) (*graph.Client, *atomic.Int32) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			conn.Close()
		}
	}))
	t.Cleanup(srv.Close)
	c := graph.New(staticTokens("t"))
	c.BaseURL = srv.URL + "/v1.0"
	c.Sleep = func(context.Context, time.Duration) error { return nil }
	return c, &hits
}

func TestTransportErrorNotRetriedForPOST(t *testing.T) {
	c, hits := dropping(t)
	_, err := c.Do(context.Background(), "POST", "/me/sendMail", nil, map[string]any{"message": map[string]any{}})
	if err == nil {
		t.Fatal("no error")
	}
	if n := hits.Load(); n != 1 {
		t.Fatalf("POST sent %d times, want 1", n)
	}
}

func TestTransportErrorRetriedForGET(t *testing.T) {
	c, hits := dropping(t)
	if _, err := c.Do(context.Background(), "GET", "/me", nil, nil); err == nil {
		t.Fatal("no error")
	}
	if n := hits.Load(); n != 4 {
		t.Fatalf("GET sent %d times, want 4", n)
	}
}

type transientErr struct{}

func (transientErr) Error() string   { return "token refresh failed: HTTP 503" }
func (transientErr) Transient() bool { return true }

// flakyTokens fails with err for the first n calls, then hands out a token.
type flakyTokens struct {
	n   int
	err error
}

func (f *flakyTokens) Token(context.Context) (string, error) {
	if f.n > 0 {
		f.n--
		return "", f.err
	}
	return "t", nil
}

func TestTransientTokenErrorRetried(t *testing.T) {
	c, f := graphtest.New(t, func(graphtest.Request) graphtest.Response { return graphtest.Response{JSON: map[string]any{}} })
	c.Tokens = &flakyTokens{n: 2, err: transientErr{}}
	if _, err := c.Do(context.Background(), "POST", "/me/sendMail", nil, map[string]any{}); err != nil {
		t.Fatalf("err = %v, want success after two transient token failures", err)
	}
	if len(f.Requests) != 1 || len(f.Sleeps) != 2 {
		t.Fatalf("%d requests, %d sleeps; want 1 and 2", len(f.Requests), len(f.Sleeps))
	}

	c.Tokens = &flakyTokens{n: 10, err: transientErr{}}
	_, err := c.Do(context.Background(), "GET", "/me", nil, nil)
	if !errors.Is(err, transientErr{}) {
		t.Fatalf("err = %v, want the token error once attempts run out", err)
	}
}

func TestPermanentTokenErrorNotRetried(t *testing.T) {
	c, f := graphtest.New(t, func(graphtest.Request) graphtest.Response { return graphtest.Response{JSON: map[string]any{}} })
	c.Tokens = &flakyTokens{n: 1, err: errors.New("Not authenticated")}
	if _, err := c.Do(context.Background(), "GET", "/me", nil, nil); err == nil {
		t.Fatal("no error")
	}
	if len(f.Requests) != 0 || len(f.Sleeps) != 0 {
		t.Fatalf("%d requests, %d sleeps; want none", len(f.Requests), len(f.Sleeps))
	}
}

// Graph may already have acted on a request it answered 503 or 504 (a
// gateway timeout can come after the mail went out), so only a GET is
// resent. A 429 means Graph throttled the request without acting on it.
func TestServerErrorNotRetriedForWrites(t *testing.T) {
	for _, method := range []string{"POST", "PATCH", "DELETE"} {
		for _, status := range []int{http.StatusServiceUnavailable, http.StatusGatewayTimeout} {
			c, f := graphtest.New(t, func(graphtest.Request) graphtest.Response {
				return graphtest.Response{Status: status, Header: map[string]string{"Retry-After": "1"}}
			})
			_, err := c.Do(context.Background(), method, "/me/events/ev1/accept", nil, map[string]any{"sendResponse": true})
			var api *graph.APIError
			if !errors.As(err, &api) || api.Status != status {
				t.Fatalf("%s %d: err = %v", method, status, err)
			}
			if len(f.Requests) != 1 || len(f.Sleeps) != 0 {
				t.Fatalf("%s %d: sent %d times, slept %v; want once, no sleep", method, status, len(f.Requests), f.Sleeps)
			}
		}
	}
}

func TestThrottledWriteRetried(t *testing.T) {
	calls := 0
	c, f := graphtest.New(t, func(graphtest.Request) graphtest.Response {
		calls++
		if calls == 1 {
			return graphtest.Response{Status: http.StatusTooManyRequests, Header: map[string]string{"Retry-After": "3"}}
		}
		return graphtest.Response{Status: http.StatusAccepted}
	})
	if _, err := c.Do(context.Background(), "POST", "/me/events/ev1/accept", nil, map[string]any{"sendResponse": true}); err != nil {
		t.Fatal(err)
	}
	if len(f.Requests) != 2 || len(f.Sleeps) != 1 || f.Sleeps[0] != 3*time.Second {
		t.Fatalf("requests %d, sleeps %v", len(f.Requests), f.Sleeps)
	}
}

func TestServerErrorRetriedForGET(t *testing.T) {
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusGatewayTimeout} {
		calls := 0
		c, f := graphtest.New(t, func(graphtest.Request) graphtest.Response {
			calls++
			if calls == 1 {
				return graphtest.Response{Status: status}
			}
			return graphtest.Response{JSON: map[string]any{"ok": true}}
		})
		got, err := c.Do(context.Background(), "GET", "/me", nil, nil)
		if err != nil || got["ok"] != true || len(f.Requests) != 2 {
			t.Fatalf("%d: got %v, %v after %d requests", status, got, err, len(f.Requests))
		}
	}
}
