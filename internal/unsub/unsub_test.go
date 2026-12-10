package unsub

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func headers(kv ...string) []any {
	out := []any{}
	for i := 0; i < len(kv); i += 2 {
		out = append(out, map[string]any{"name": kv[i], "value": kv[i+1]})
	}
	return out
}

func TestParse(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"", nil},
		{"<mailto:u@example.com?subject=unsubscribe>", []string{"mailto:u@example.com?subject=unsubscribe"}},
		{"<mailto:u@example.com>, <https://example.com/u?x=1>", []string{"mailto:u@example.com", "https://example.com/u?x=1"}},
		{"<https://example.com/u>,<mailto:u@example.com>", []string{"https://example.com/u", "mailto:u@example.com"}},
		// Folded across lines, with whitespace inside the brackets.
		{"<https://example.com/\r\n u?id=1>,\r\n <mailto:u@example.com>", []string{"https://example.com/u?id=1", "mailto:u@example.com"}},
		// Comments are skipped, nested ones too.
		{"(Use this (or the next) one) <mailto:u@example.com> (web) , <https://example.com/u>", []string{"mailto:u@example.com", "https://example.com/u"}},
		// Anything but a comma after an entry ends the list.
		{"<mailto:u@example.com> junk, <https://example.com/u>", []string{"mailto:u@example.com"}},
		// An entry without brackets ends it too.
		{"https://example.com/u", nil},
		{"<mailto:u@example.com>, https://example.com/u", []string{"mailto:u@example.com"}},
		{"<mailto:u@example.com", nil},
		{"<>, <mailto:u@example.com>", []string{"mailto:u@example.com"}},
	}
	for _, c := range cases {
		if got := Parse(c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Parse(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestFromHeaders(t *testing.T) {
	info, ok := FromHeaders(headers(
		"Received", "from x",
		"list-unsubscribe", "<mailto:u@example.com?subject=unsubscribe>, <http://example.com/plain>, <https://example.com/one>, <https://example.com/two>, <ftp://example.com/x>",
		"List-Unsubscribe-Post", "List-Unsubscribe=One-Click",
	))
	if !ok {
		t.Fatal("not ok")
	}
	want := Info{
		Mailto:   []string{"mailto:u@example.com?subject=unsubscribe"},
		URLs:     []string{"http://example.com/plain", "https://example.com/one", "https://example.com/two"},
		OneClick: true,
	}
	if !reflect.DeepEqual(info, want) {
		t.Fatalf("got %+v", info)
	}
	if info.OneClickURL() != "https://example.com/one" {
		t.Fatalf("one-click URL %q", info.OneClickURL())
	}
}

func TestFromHeadersOneClickNeedsPostHeaderAndHTTPS(t *testing.T) {
	cases := []struct {
		name string
		hdrs []any
		want bool
	}{
		{"no post header", headers("List-Unsubscribe", "<https://example.com/u>"), false},
		{"other post value", headers("List-Unsubscribe", "<https://example.com/u>", "List-Unsubscribe-Post", "List-Unsubscribe=Yes"), false},
		{"http only", headers("List-Unsubscribe", "<http://example.com/u>", "List-Unsubscribe-Post", "List-Unsubscribe=One-Click"), false},
		{"mailto only", headers("List-Unsubscribe", "<mailto:u@example.com>", "List-Unsubscribe-Post", "List-Unsubscribe=One-Click"), false},
		{"folded value, other case", headers("List-Unsubscribe", "<https://example.com/u>", "list-unsubscribe-post", " list-unsubscribe=one-click\r\n "), true},
	}
	for _, c := range cases {
		info, ok := FromHeaders(c.hdrs)
		if !ok || info.OneClick != c.want {
			t.Errorf("%s: ok=%v one_click=%v, want %v", c.name, ok, info.OneClick, c.want)
		}
		if !c.want && info.OneClickURL() != "" {
			t.Errorf("%s: one-click URL %q", c.name, info.OneClickURL())
		}
	}
}

func TestFromHeadersNothingUsable(t *testing.T) {
	for _, hdrs := range [][]any{
		nil,
		headers("Subject", "hi"),
		headers("List-Unsubscribe", "https://example.com/no-brackets"),
		headers("List-Unsubscribe", "<ftp://example.com/x>"),
		{"not an object", map[string]any{"name": 1}},
	} {
		if info, ok := FromHeaders(hdrs); ok {
			t.Errorf("%v: got %+v", hdrs, info)
		}
	}
}

func TestFromHeadersFirstListHeaderWins(t *testing.T) {
	info, _ := FromHeaders(headers("List-Unsubscribe", "<mailto:a@example.com>", "List-Unsubscribe", "<mailto:b@example.com>"))
	if !reflect.DeepEqual(info.Mailto, []string{"mailto:a@example.com"}) {
		t.Fatalf("got %v", info.Mailto)
	}
}

func TestPostSendsOneClickRequest(t *testing.T) {
	var got *http.Request
	var body string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got, body = r, string(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	status, err := Post(context.Background(), srv.Client(), srv.URL+"/unsub?id=abc")
	if err != nil || status != 200 {
		t.Fatalf("status %d, err %v", status, err)
	}
	if got.Method != "POST" || got.URL.RequestURI() != "/unsub?id=abc" || body != "List-Unsubscribe=One-Click" {
		t.Fatalf("%s %s %q", got.Method, got.URL.RequestURI(), body)
	}
	if got.Header.Get("Content-Type") != "application/x-www-form-urlencoded" || got.Header.Get("Cookie") != "" || got.Header.Get("Authorization") != "" {
		t.Fatalf("headers %v", got.Header)
	}
}

func TestPostErrors(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/moved" {
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "https://")
	c := srv.Client()
	c.CheckRedirect = NewClient().CheckRedirect

	status, err := Post(context.Background(), c, srv.URL+"/gone")
	if status != 404 || err == nil || err.Error() != "one-click unsubscribe POST to "+host+" returned HTTP 404" {
		t.Fatalf("404: %d %v", status, err)
	}
	// Redirects aren't followed: the 302 itself comes back as a failure.
	status, err = Post(context.Background(), c, srv.URL+"/moved")
	if status != 302 || err == nil {
		t.Fatalf("redirect: %d %v", status, err)
	}
	for _, bad := range []string{"http://example.com/u", "mailto:u@example.com", "https://", "::"} {
		if _, err := Post(context.Background(), c, bad); err == nil || !strings.Contains(err.Error(), "needs an https URL") {
			t.Fatalf("%q: %v", bad, err)
		}
	}
}

func TestNewClientRefusesNonPublicAddresses(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request reached a loopback server")
	}))
	defer srv.Close()
	_, err := Post(context.Background(), NewClient(), srv.URL+"/u")
	if err == nil || !strings.Contains(err.Error(), "refusing to connect to non-public address 127.0.0.1") {
		t.Fatalf("err %v", err)
	}
	if strings.Contains(err.Error(), "/u") {
		t.Fatalf("error repeats the URL: %v", err)
	}
}

func TestPublicOnly(t *testing.T) {
	for addr, public := range map[string]bool{
		"93.184.215.14:443":      true,
		"[2606:2800:21f::1]:443": true,
		"127.0.0.1:443":          false,
		"10.1.2.3:443":           false,
		"172.16.0.1:443":         false,
		"192.168.1.10:443":       false,
		"169.254.169.254:80":     false,
		"100.100.1.1:443":        false,
		"0.0.0.0:443":            false,
		"[::1]:443":              false,
		"[fd00::1]:443":          false,
		"[fe80::1]:443":          false,
		"[::ffff:127.0.0.1]:443": false,
	} {
		if err := publicOnly("tcp", addr, nil); (err == nil) != public {
			t.Errorf("%s: err %v, want public=%v", addr, err, public)
		}
	}
}
