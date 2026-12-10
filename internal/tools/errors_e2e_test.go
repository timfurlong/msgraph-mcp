package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/timfurlong/msgraph-mcp/internal/auth"
	"github.com/timfurlong/msgraph-mcp/internal/graphtest"
)

func TestToolErrorsEndToEnd(t *testing.T) {
	cases := map[string]M{
		"list_messages":   nil,
		"search_messages": {"query": "x"},
		"get_message":     {"message_id": "m1"},
		"list_folders":    nil,
		"list_rules":      nil,
		"list_events":     {"calendar_id": "c", "start_datetime": "a", "end_datetime": "b"},
		"list_chats":      nil,
		"whoami":          nil,
		"batch_mark_read": {"message_ids": []any{"m1"}},
	}
	for tool, args := range cases {
		cs, _ := newSession(t, func(graphtest.Request) graphtest.Response {
			return graphtest.Error(403, "ErrorAccessDenied", "Access is denied.")
		})
		if msg := callErr(t, cs, tool, args); msg != "Graph API 403: ErrorAccessDenied — Access is denied." {
			t.Fatalf("%s: %q", tool, msg)
		}
	}
}

type failTokens struct{ err error }

func (f failTokens) Token(context.Context) (string, error) { return "", f.err }

// A token refresh Entra answered with a 5xx reaches the caller as a
// transient error (after the client's retries), never as the sign-in hint;
// a refresh token Entra refused does.
func TestTokenErrorsEndToEnd(t *testing.T) {
	transient := &auth.TokenRefreshError{Status: 503}
	for _, c := range []struct {
		err  error
		want string
	}{
		{transient, transient.Error()},
		{auth.ErrNotAuthenticated, auth.LoginHint},
	} {
		g, f := graphtest.New(t, nil)
		g.Tokens = failTokens{c.err}
		cs := sessionFor(t, g)
		msg := callErr(t, cs, "delta_messages", M{"folder": "inbox"})
		if msg != c.want {
			t.Fatalf("msg = %q, want %q", msg, c.want)
		}
		if c.err == transient && strings.Contains(msg, "Not authenticated") {
			t.Fatalf("transient refresh failure reads as a sign-in problem: %q", msg)
		}
		if len(f.Requests) != 0 {
			t.Fatalf("%d Graph requests without a token", len(f.Requests))
		}
	}
}
