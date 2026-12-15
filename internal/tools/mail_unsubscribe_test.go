package tools

import (
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/timfurlong/msgraph-mcp/internal/graphtest"
	"github.com/timfurlong/msgraph-mcp/internal/trim"
)

// hdrs builds Graph internetMessageHeaders from name/value pairs.
func hdrs(kv ...string) []any {
	out := []any{M{"name": "Received", "value": "from mx.example.com"}}
	for i := 0; i < len(kv); i += 2 {
		out = append(out, M{"name": kv[i], "value": kv[i+1]})
	}
	return out
}

// listMail answers Graph for one promo message: its trimmed fields, its
// headers when $select asks for them, and 202 for the unsubscribe action.
func listMail(headers []any) graphtest.Handler {
	return func(r graphtest.Request) graphtest.Response {
		if r.Method == "POST" {
			return graphtest.Response{Status: 202}
		}
		msg := M{"id": "m1", "subject": "Deals", "from": M{"emailAddress": M{"name": "Shop", "address": "news@example.com"}}}
		if strings.Contains(r.Query.Get("$select"), "internetMessageHeaders") {
			msg["internetMessageHeaders"] = headers
		}
		return jsonOK(msg)
	}
}

// oneClickServer is a sender's one-click endpoint. It records each request
// and answers with status.
type oneClickServer struct {
	mu     sync.Mutex
	bodies []string
	paths  []string
	url    string
}

func newOneClickServer(t *testing.T, status int) *oneClickServer {
	t.Helper()
	s := &oneClickServer{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.bodies = append(s.bodies, r.Method+" "+string(b))
		s.paths = append(s.paths, r.URL.RequestURI())
		s.mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	s.url = srv.URL
	prev := oneClickClient
	oneClickClient = srv.Client()
	t.Cleanup(func() { oneClickClient = prev })
	return s
}

func (s *oneClickServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.bodies)
}

func posts(f *graphtest.Fake) []graphtest.Request {
	var out []graphtest.Request
	for _, r := range f.Requests {
		if r.Method == "POST" {
			out = append(out, r)
		}
	}
	return out
}

func TestGetMessageIncludesUnsubscribe(t *testing.T) {
	headers := hdrs(
		"List-Unsubscribe", "<mailto:u@example.com?subject=unsubscribe>, <https://example.com/u?id=1>",
		"List-Unsubscribe-Post", "List-Unsubscribe=One-Click",
	)
	cs, f := newSession(t, listMail(headers))
	got := callJSON(t, cs, "get_message", M{"message_id": "m1", "include_raw": true})
	if len(f.Requests) != 2 {
		t.Fatalf("%d requests", len(f.Requests))
	}
	var plain, selected int
	for _, r := range f.Requests {
		if r.Path != "/me/messages/m1" {
			t.Fatalf("path %s", r.Path)
		}
		switch r.Query.Get("$select") {
		case "":
			plain++
		case "internetMessageHeaders":
			selected++
		}
	}
	if plain != 1 || selected != 1 {
		t.Fatalf("requests %+v", f.Requests)
	}
	want := `{"one_click": true, "mailto": ["mailto:u@example.com?subject=unsubscribe"], "urls": ["https://example.com/u?id=1"]}`
	var w any
	_ = jsonUnmarshal(want, &w)
	if !reflect.DeepEqual(got["unsubscribe"], w) {
		t.Fatalf("unsubscribe %v", got["unsubscribe"])
	}
	raw := got["raw"].(M)
	if len(raw["internetMessageHeaders"].([]any)) != 3 || raw["subject"] != "Deals" {
		t.Fatalf("raw %v", raw)
	}
}

func TestGetMessageUnsubscribeNullWithoutHeader(t *testing.T) {
	cs, _ := newSession(t, listMail(hdrs()))
	got := callJSON(t, cs, "get_message", M{"message_id": "m1"})
	if v, ok := got["unsubscribe"]; !ok || v != nil {
		t.Fatalf("unsubscribe %v (present %v)", v, ok)
	}
	if _, ok := got["raw"]; ok {
		t.Fatal("raw without include_raw")
	}
}

func TestGetMessageHeaderRequestFails(t *testing.T) {
	cs, _ := newSession(t, func(r graphtest.Request) graphtest.Response {
		if r.Query.Has("$select") {
			return graphtest.Error(404, "ErrorItemNotFound", "gone")
		}
		return jsonOK(M{"id": "m1"})
	})
	if msg := callErr(t, cs, "get_message", M{"message_id": "m1"}); msg != "Graph API 404: ErrorItemNotFound — gone" {
		t.Fatalf("msg %q", msg)
	}
}

func TestListMessagesIncludeUnsubscribe(t *testing.T) {
	headers := hdrs("List-Unsubscribe", "<https://example.com/u>")
	cs, f := newSession(t, func(r graphtest.Request) graphtest.Response {
		m := M{"id": "m1"}
		if r.Query.Has("$select") {
			m["internetMessageHeaders"] = headers
		}
		return jsonOK(M{"value": []any{m, M{"id": "m2"}}})
	})
	got := callJSON(t, cs, "list_messages", M{"include_unsubscribe": true, "unread_only": true})
	q := f.Last().Query
	if q.Get("$select") != messageFields+",internetMessageHeaders,"+trim.MeetingTypeField || q.Get("$filter") == "" || q.Get("$top") != "25" {
		t.Fatalf("query %v", q)
	}
	items := got["items"].([]any)
	first := items[0].(M)["unsubscribe"].(M)
	if first["one_click"] != false || first["urls"].([]any)[0] != "https://example.com/u" {
		t.Fatalf("first %v", first)
	}
	if v, ok := items[1].(M)["unsubscribe"]; !ok || v != nil {
		t.Fatalf("second %v", items[1])
	}

	got = callJSON(t, cs, "list_messages", nil)
	if f.Last().Query.Has("$select") {
		t.Fatalf("default list selected %v", f.Last().Query)
	}
	if _, ok := got["items"].([]any)[0].(M)["unsubscribe"]; ok {
		t.Fatal("unsubscribe without include_unsubscribe")
	}
}

func TestSearchMessagesIncludeUnsubscribe(t *testing.T) {
	cs, f := newSession(t, oneMessage)
	got := callJSON(t, cs, "search_messages", M{"query": "unsubscribe", "include_unsubscribe": true})
	q := f.Last().Query
	if q.Get("$select") != messageFields+",internetMessageHeaders,"+trim.MeetingTypeField || q.Get("$search") != `"unsubscribe"` {
		t.Fatalf("query %v", q)
	}
	if v, ok := got["items"].([]any)[0].(M)["unsubscribe"]; !ok || v != nil {
		t.Fatalf("item %v", got["items"])
	}
}

func TestUnsubscribeOneClick(t *testing.T) {
	sender := newOneClickServer(t, 200)
	cs, f := newSession(t, listMail(hdrs(
		"List-Unsubscribe", "<mailto:u@example.com>, <"+sender.url+"/u?id=1>",
		"List-Unsubscribe-Post", "List-Unsubscribe=One-Click",
	)))
	got := callJSON(t, cs, "unsubscribe_message", M{"message_id": "m1"})
	if r := f.Requests[0]; r.Path != "/me/messages/m1" || r.Query.Get("$select") != "subject,from,sender,internetMessageHeaders" {
		t.Fatalf("read %s %v", r.Path, r.Query)
	}
	if len(posts(f)) != 0 {
		t.Fatal("called Graph's unsubscribe action")
	}
	if sender.count() != 1 || sender.bodies[0] != "POST List-Unsubscribe=One-Click" || sender.paths[0] != "/u?id=1" {
		t.Fatalf("sender got %v %v", sender.bodies, sender.paths)
	}
	if got["method"] != "one_click" || got["url"] != sender.url+"/u?id=1" || got["status"] != float64(200) || got["subject"] != "Deals" {
		t.Fatalf("got %v", got)
	}
	if got["from"].(M)["address"] != "news@example.com" {
		t.Fatalf("from %v", got["from"])
	}
	if _, ok := got["one_click_error"]; ok {
		t.Fatalf("one_click_error %v", got)
	}
}

func TestUnsubscribeFallsBackToMailto(t *testing.T) {
	sender := newOneClickServer(t, 500)
	cs, f := newSession(t, listMail(hdrs(
		"List-Unsubscribe", "<"+sender.url+"/u>, <mailto:u@example.com?subject=stop>",
		"List-Unsubscribe-Post", "List-Unsubscribe=One-Click",
	)))
	got := callJSON(t, cs, "unsubscribe_message", M{"message_id": "m1", "mailbox": "alice@example.com"})
	p := posts(f)
	if len(p) != 1 || p[0].RawPath != "/beta/users/alice%40example.com/messages/m1/unsubscribe" || len(p[0].RawBody) != 0 {
		t.Fatalf("posts %+v", p)
	}
	host := strings.TrimPrefix(sender.url, "https://")
	if got["method"] != "mailto" || got["mailto"] != "mailto:u@example.com?subject=stop" || got["moved_to"] != "deleteditems" ||
		got["one_click_error"] != "one-click unsubscribe POST to "+host+" returned HTTP 500" {
		t.Fatalf("got %v", got)
	}
}

func TestUnsubscribeOneClickFailureWithoutMailto(t *testing.T) {
	sender := newOneClickServer(t, 404)
	cs, f := newSession(t, listMail(hdrs(
		"List-Unsubscribe", "<"+sender.url+"/u>",
		"List-Unsubscribe-Post", "List-Unsubscribe=One-Click",
	)))
	msg := callErr(t, cs, "unsubscribe_message", M{"message_id": "m1"})
	if msg != "one-click unsubscribe POST to "+strings.TrimPrefix(sender.url, "https://")+" returned HTTP 404" || len(posts(f)) != 0 {
		t.Fatalf("msg %q", msg)
	}
}

func TestUnsubscribeMailtoOnly(t *testing.T) {
	cs, f := newSession(t, listMail(hdrs("List-Unsubscribe", "<mailto:u@example.com>")))
	got := callJSON(t, cs, "unsubscribe_message", M{"message_id": "m1"})
	if p := posts(f); len(p) != 1 || p[0].Path != "/beta/me/messages/m1/unsubscribe" {
		t.Fatalf("posts %+v", p)
	}
	if got["method"] != "mailto" || got["mailto"] != "mailto:u@example.com" {
		t.Fatalf("got %v", got)
	}
}

func TestUnsubscribeForcedMethod(t *testing.T) {
	sender := newOneClickServer(t, 200)
	oneClickAndMailto := hdrs(
		"List-Unsubscribe", "<"+sender.url+"/u>, <mailto:u@example.com>",
		"List-Unsubscribe-Post", "List-Unsubscribe=One-Click",
	)
	cs, f := newSession(t, listMail(oneClickAndMailto))
	got := callJSON(t, cs, "unsubscribe_message", M{"message_id": "m1", "method": "mailto"})
	if got["method"] != "mailto" || len(posts(f)) != 1 || sender.count() != 0 {
		t.Fatalf("mailto: %v", got)
	}

	cs, f = newSession(t, listMail(hdrs("List-Unsubscribe", "<mailto:u@example.com>")))
	msg := callErr(t, cs, "unsubscribe_message", M{"message_id": "m1", "method": "one_click"})
	if !strings.HasPrefix(msg, "message doesn't offer one-click unsubscribe") || !strings.Contains(msg, "use method=mailto") || len(posts(f)) != 0 {
		t.Fatalf("one_click: %q", msg)
	}

	cs, _ = newSession(t, listMail(hdrs("List-Unsubscribe", "<"+sender.url+"/u>")))
	msg = callErr(t, cs, "unsubscribe_message", M{"message_id": "m1", "method": "mailto"})
	if !strings.HasPrefix(msg, "message's List-Unsubscribe has no mailto: entry.") || !strings.Contains(msg, "browser: "+sender.url+"/u") {
		t.Fatalf("mailto missing: %q", msg)
	}
	if sender.count() != 0 {
		t.Fatal("contacted the sender")
	}
}

func TestUnsubscribeNothingToActOn(t *testing.T) {
	cases := map[string]struct {
		headers []any
		want    string
	}{
		"no header": {hdrs(), "message has no List-Unsubscribe header"},
		"web only":  {hdrs("List-Unsubscribe", "<https://example.com/prefs>, <http://example.com/u>"), "message's List-Unsubscribe offers only web links without one-click support, which need a browser: https://example.com/prefs, http://example.com/u"},
	}
	for name, c := range cases {
		cs, f := newSession(t, listMail(c.headers))
		msg := callErr(t, cs, "unsubscribe_message", M{"message_id": "m1"})
		if !strings.HasPrefix(msg, c.want) || len(posts(f)) != 0 {
			t.Fatalf("%s: %q", name, msg)
		}
	}
}

func TestUnsubscribeRejectsUnknownMethod(t *testing.T) {
	cs, f := newSession(t, listMail(hdrs()))
	msg := callErr(t, cs, "unsubscribe_message", M{"message_id": "m1", "method": "web"})
	if !strings.Contains(msg, "method") || len(f.Requests) != 0 {
		t.Fatalf("msg %q, %d requests", msg, len(f.Requests))
	}
}

func TestBatchUnsubscribe(t *testing.T) {
	sender := newOneClickServer(t, 200)
	byID := map[string][]any{
		"click":  hdrs("List-Unsubscribe", "<"+sender.url+"/u>", "List-Unsubscribe-Post", "List-Unsubscribe=One-Click"),
		"mail":   hdrs("List-Unsubscribe", "<mailto:u@example.com>"),
		"none":   hdrs(),
		"broken": nil,
	}
	cs, f := newSession(t, func(r graphtest.Request) graphtest.Response {
		if r.Method == "POST" {
			return graphtest.Response{Status: 202}
		}
		id := strings.TrimPrefix(r.Path, "/me/messages/")
		if id == "broken" {
			return graphtest.Error(404, "ErrorItemNotFound", "gone")
		}
		return jsonOK(M{"id": id, "internetMessageHeaders": byID[id]})
	})
	got := callJSON(t, cs, "batch_unsubscribe_messages", M{"message_ids": []any{"click", "mail", "none", "broken"}})
	results := got["results"].([]any)
	want := []struct {
		id, method string
		ok         bool
	}{{"click", "one_click", true}, {"mail", "mailto", true}, {"none", "", false}, {"broken", "", false}}
	for i, w := range want {
		r := results[i].(M)
		if r["id"] != w.id || r["ok"] != w.ok {
			t.Fatalf("result %d: %v", i, r)
		}
		if w.ok && r["method"] != w.method {
			t.Fatalf("result %d method: %v", i, r)
		}
		if !w.ok && r["error"] == nil {
			t.Fatalf("result %d has no error: %v", i, r)
		}
	}
	if results[3].(M)["error"] != "Graph API 404: ErrorItemNotFound — gone" {
		t.Fatalf("broken: %v", results[3])
	}
	s := got["summary"].(M)
	if s["total"] != float64(4) || s["succeeded"] != float64(2) || s["failed"] != float64(2) {
		t.Fatalf("summary %v", s)
	}
	if p := posts(f); len(p) != 1 || p[0].Path != "/beta/me/messages/mail/unsubscribe" || sender.count() != 1 {
		t.Fatalf("posts %+v, sender %d", p, sender.count())
	}
}

func TestBatchUnsubscribeLimits(t *testing.T) {
	cs, f := newSession(t, listMail(hdrs()))
	if msg := callErr(t, cs, "batch_unsubscribe_messages", M{"message_ids": []any{}}); msg != "`message_ids` must be a non-empty list" {
		t.Fatalf("empty: %q", msg)
	}
	ids := make([]any, 101)
	for i := range ids {
		ids[i] = "m"
	}
	if msg := callErr(t, cs, "batch_unsubscribe_messages", M{"message_ids": ids}); msg != "`message_ids` exceeds maximum of 100 per call" {
		t.Fatalf("too many: %q", msg)
	}
	if len(f.Requests) != 0 {
		t.Fatal("called Graph")
	}
}
