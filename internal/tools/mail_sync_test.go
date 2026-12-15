package tools

import (
	"strings"
	"testing"

	"github.com/timfurlong/msgraph-mcp/internal/graphtest"
)

const (
	deltaNext  = "https://graph.microsoft.com/v1.0/me/mailFolders('inbox')/messages/delta?$skiptoken=abc"
	deltaFinal = "https://graph.microsoft.com/v1.0/me/mailFolders('inbox')/messages/delta?$deltatoken=xyz"
)

// fullDelta is a message as Graph returns it in a delta page with the
// $select delta_messages sends.
func fullDelta(id string) M {
	return M{
		"@odata.type":             "#microsoft.graph.message",
		"id":                      id,
		"subject":                 "Lunch?",
		"from":                    M{"emailAddress": M{"name": "Alice", "address": "alice@example.com"}},
		"toRecipients":            []any{M{"emailAddress": M{"name": "Bob", "address": "bob@example.com"}}},
		"ccRecipients":            []any{},
		"receivedDateTime":        "2026-12-10T15:00:00Z",
		"sentDateTime":            "2026-12-10T14:59:58Z",
		"bodyPreview":             "Are you free at noon",
		"isRead":                  true,
		"isDraft":                 false,
		"hasAttachments":          false,
		"importance":              "high",
		"flag":                    M{"flagStatus": "flagged"},
		"categories":              []any{},
		"conversationId":          "conv1",
		"webLink":                 "https://outlook.office365.com/owa/?ItemID=" + id,
		"parentFolderId":          "inbox-id",
		"inferenceClassification": "focused",
	}
}

func TestDeltaMessagesStartsRound(t *testing.T) {
	cs, f := newSession(t, func(graphtest.Request) graphtest.Response {
		return jsonOK(M{
			"@odata.nextLink": deltaNext,
			"value": []any{
				fullDelta("m1"),
				M{"@odata.type": "#microsoft.graph.message", "id": "m2", "@removed": M{"reason": "deleted"}},
			},
		})
	})
	got := callJSON(t, cs, "delta_messages", M{"page_size": 50})
	r := f.Last()
	if r.Method != "GET" || r.Path != "/me/mailFolders/inbox/messages/delta" {
		t.Fatalf("request %s %s", r.Method, r.Path)
	}
	if got := r.Header.Get("Prefer"); got != `IdType="ImmutableId", odata.maxpagesize=50` {
		t.Fatalf("Prefer = %q", got)
	}
	sel := r.Query.Get("$select")
	for _, field := range []string{"isRead", "flag", "inferenceClassification", "parentFolderId", "conversationId", "bodyPreview", "receivedDateTime", "from", "toRecipients", "ccRecipients", "webLink", "importance", "hasAttachments"} {
		if !strings.Contains(","+sel+",", ","+field+",") {
			t.Fatalf("$select %q lacks %s", sel, field)
		}
	}
	if strings.Contains(sel, "body,") || strings.HasSuffix(sel, ",body") {
		t.Fatalf("$select asks for the body: %q", sel)
	}
	eq(t, "page", got, M{
		"messages": []any{M{
			"id":                       "m1",
			"subject":                  "Lunch?",
			"from":                     M{"name": "Alice", "address": "alice@example.com"},
			"to":                       []any{M{"name": "Bob", "address": "bob@example.com"}},
			"cc":                       []any{},
			"received":                 "2026-12-10T15:00:00Z",
			"sent":                     "2026-12-10T14:59:58Z",
			"snippet":                  "Are you free at noon",
			"body_type":                nil,
			"is_read":                  true,
			"is_draft":                 false,
			"has_attachments":          false,
			"importance":               "high",
			"flag":                     "flagged",
			"categories":               []any{},
			"conversation_id":          "conv1",
			"web_link":                 "https://outlook.office365.com/owa/?ItemID=m1",
			"parent_folder_id":         "inbox-id",
			"inference_classification": "focused",
			"meeting_message_type":     nil,
		}},
		"removed":  []any{"m2"},
		"cursor":   deltaNext,
		"complete": false,
	})
}

func TestDeltaMessagesDefaultsAndMailbox(t *testing.T) {
	cs, f := newSession(t, func(graphtest.Request) graphtest.Response {
		return jsonOK(M{"@odata.deltaLink": deltaFinal, "value": []any{}})
	})
	got := callJSON(t, cs, "delta_messages", M{"folder": "archive", "mailbox": "shared@example.com"})
	r := f.Last()
	if r.RawPath != "/users/shared%40example.com/mailFolders/archive/messages/delta" {
		t.Fatalf("path %s", r.RawPath)
	}
	if got := r.Header.Get("Prefer"); got != `IdType="ImmutableId", odata.maxpagesize=100` {
		t.Fatalf("Prefer = %q, want the default page size 100", got)
	}
	eq(t, "page", got, M{"messages": []any{}, "removed": []any{}, "cursor": deltaFinal, "complete": true})
}

func TestDeltaMessagesFollowsCursor(t *testing.T) {
	cs, f := newSession(t, func(graphtest.Request) graphtest.Response {
		return jsonOK(M{"@odata.deltaLink": deltaFinal, "value": []any{fullDelta("m3")}})
	})
	got := callJSON(t, cs, "delta_messages", M{"cursor": deltaNext, "page_size": 10})
	r := f.Last()
	if r.Query.Get("$skiptoken") != "abc" || r.Query.Has("$select") {
		t.Fatalf("continuation %s %v, want the cursor as-is", r.Path, r.Query)
	}
	if got := r.Header.Get("Prefer"); got != `IdType="ImmutableId", odata.maxpagesize=10` {
		t.Fatalf("Prefer = %q", got)
	}
	if got["complete"] != true || got["cursor"] != deltaFinal || len(got["messages"].([]any)) != 1 {
		t.Fatalf("got %v", got)
	}
}

// Graph may describe an update by its changed properties alone. Trimming
// that would report missing fields as false or empty (an unread flagged
// message as read and unflagged), so the tool fetches the whole message.
func TestDeltaMessagesFillsPartialUpdate(t *testing.T) {
	cs, f := newSession(t, func(r graphtest.Request) graphtest.Response {
		switch r.Path {
		case "/me/mailFolders/inbox/messages/delta":
			return jsonOK(M{"@odata.deltaLink": deltaFinal, "value": []any{
				M{"@odata.type": "#microsoft.graph.message", "id": "m1", "isRead": true},
				M{"@odata.type": "#microsoft.graph.message", "id": "gone", "isRead": true},
			}})
		case "/me/messages/m1":
			return jsonOK(fullDelta("m1"))
		}
		return graphtest.Error(404, "ErrorItemNotFound", "The specified object was not found in the store.")
	})
	got := callJSON(t, cs, "delta_messages", nil)
	msgs := got["messages"].([]any)
	if f.Requests[1].Path != "/me/messages/m1" {
		t.Fatalf("fill-in GET %s", f.Requests[1].Path)
	}
	if len(msgs) != 1 || msgs[0].(M)["flag"] != "flagged" || msgs[0].(M)["received"] != "2026-12-10T15:00:00Z" {
		t.Fatalf("messages %v", msgs)
	}
	eq(t, "removed", got["removed"], []any{"gone"})
	for _, r := range f.Requests[1:] {
		if r.Query.Get("$select") == "" {
			t.Fatalf("fill-in GET %s without $select", r.Path)
		}
	}
}

func TestDeltaMessagesExpiredCursor(t *testing.T) {
	cases := []graphtest.Response{
		graphtest.Error(410, "SyncStateNotFound", "The sync state is not found."),
		graphtest.Error(410, "Unknown", "Gone"),
		graphtest.Error(400, "syncStateNotFound", "Sync state not found."),
		graphtest.Error(400, "resyncRequired", "Resync required. Replace any local cached copies."),
		graphtest.Error(400, "ErrorInvalidSyncStateData", "The SyncStateData is invalid."),
		// What Graph answers for a cursor whose token it can't read.
		graphtest.Error(400, "BadRequest", "Badly formed token."),
	}
	for _, resp := range cases {
		cs, _ := newSession(t, func(graphtest.Request) graphtest.Response { return resp })
		msg := callErr(t, cs, "delta_messages", M{"cursor": deltaFinal})
		if !strings.HasPrefix(msg, "delta_expired:") {
			t.Fatalf("%v: msg %q, want a delta_expired: prefix", resp.JSON, msg)
		}
	}
	// Anything else keeps its usual text.
	cs, _ := newSession(t, func(graphtest.Request) graphtest.Response {
		return graphtest.Error(403, "ErrorAccessDenied", "Access is denied.")
	})
	if msg := callErr(t, cs, "delta_messages", M{"cursor": deltaFinal}); msg != "Graph API 403: ErrorAccessDenied — Access is denied." {
		t.Fatalf("msg %q", msg)
	}
	// A 400 on the first page is about the request, not a cursor.
	cs, _ = newSession(t, func(graphtest.Request) graphtest.Response {
		return graphtest.Error(400, "BadRequest", "Badly formed token.")
	})
	if msg := callErr(t, cs, "delta_messages", nil); strings.HasPrefix(msg, "delta_expired:") {
		t.Fatalf("msg %q: no cursor was given", msg)
	}
}

func TestDeltaMessagesValidation(t *testing.T) {
	cs, f := newSession(t, nil)
	for _, c := range []struct {
		args M
		want string
	}{
		{M{"page_size": 0}, "page_size must be an integer in 1..1000 (got 0)"},
		{M{"page_size": 1001}, "page_size must be an integer in 1..1000 (got 1001)"},
		{M{"folder": " "}, "`folder` is required"},
		{M{"cursor": "https://evil.example.com/v1.0/me/mailFolders/inbox/messages/delta"}, "Invalid cursor: must be"},
		{M{"cursor": "https://graph.microsoft.com/v1.0/me/sendMail"}, "Invalid cursor: not a messages delta link"},
		{M{"cursor": "https://graph.microsoft.com/v1.0/groups/g1/messages/delta"}, "Invalid cursor: not a messages delta link"},
	} {
		if msg := callErr(t, cs, "delta_messages", c.args); !strings.HasPrefix(msg, c.want) {
			t.Fatalf("%v: msg %q, want prefix %q", c.args, msg, c.want)
		}
	}
	if len(f.Requests) != 0 {
		t.Fatalf("called Graph %d times", len(f.Requests))
	}
}

func TestSentInConversation(t *testing.T) {
	sent := func(id, at string) M {
		return M{"id": id, "subject": "Re: Lunch?", "sentDateTime": at, "receivedDateTime": at, "conversationId": "c'1",
			"body": M{"contentType": "html", "content": "<p>" + id + "</p>"}}
	}
	cs, f := newSession(t, func(r graphtest.Request) graphtest.Response {
		if r.Query.Get("$skip") == "" {
			return jsonOK(M{"value": []any{sent("s1", "2026-12-08T10:00:00Z"), sent("s3", "2026-12-10T10:00:00Z")},
				"@odata.nextLink": "https://graph.microsoft.com/v1.0/me/mailFolders/sentitems/messages?$skip=2"})
		}
		return jsonOK(M{"value": []any{sent("s2", "2026-12-09T10:00:00Z")}})
	})
	got := callJSON(t, cs, "sent_in_conversation", M{"conversation_id": "c'1"})
	first := f.Requests[0]
	if first.Path != "/me/mailFolders/sentitems/messages" || first.Query.Get("$filter") != "conversationId eq 'c''1'" {
		t.Fatalf("request %s %v", first.Path, first.Query)
	}
	if len(f.Requests) != 2 {
		t.Fatalf("%d requests, want the next page followed", len(f.Requests))
	}
	items := got["items"].([]any)
	var ids []string
	for _, it := range items {
		m := it.(M)
		ids = append(ids, m["id"].(string))
		if m["body"] != "<p>"+m["id"].(string)+"</p>" || m["body_type"] != "html" {
			t.Fatalf("item %v lacks its body", m)
		}
	}
	if strings.Join(ids, ",") != "s3,s2,s1" {
		t.Fatalf("order %v, want newest first", ids)
	}
}

func TestSentInConversationRequiresID(t *testing.T) {
	cs, f := newSession(t, nil)
	if msg := callErr(t, cs, "sent_in_conversation", M{"conversation_id": ""}); msg != "`conversation_id` is required" {
		t.Fatalf("msg %q", msg)
	}
	if len(f.Requests) != 0 {
		t.Fatal("called Graph")
	}
}

// Mid-round, the cursor alone says which mailbox the round is for, so a
// fill-in GET goes to that mailbox.
func TestDeltaMessagesFillInUsesCursorMailbox(t *testing.T) {
	link := "https://graph.microsoft.com/v1.0/users/shared%40example.com/mailFolders('inbox')/messages/delta?$skiptoken=abc"
	cs, f := newSession(t, func(r graphtest.Request) graphtest.Response {
		if strings.HasSuffix(r.Path, "/messages/delta") {
			return jsonOK(M{"@odata.deltaLink": deltaFinal, "value": []any{M{"id": "m1", "isRead": true}}})
		}
		return jsonOK(fullDelta("m1"))
	})
	callJSON(t, cs, "delta_messages", M{"cursor": link})
	if got := f.Last().RawPath; got != "/users/shared%40example.com/messages/m1" {
		t.Fatalf("fill-in GET %s, want the cursor's mailbox", got)
	}
}
