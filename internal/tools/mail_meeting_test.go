package tools

import (
	"strings"
	"testing"

	"github.com/timfurlong/msgraph-mcp/internal/graphtest"
)

// meetingRequest is an invite as Graph returns it from get_message's
// $expand=microsoft.graph.eventMessage/event, with Prefer
// outlook.timezone="UTC".
func meetingRequest() M {
	return M{
		"@odata.type":        "#microsoft.graph.eventMessageRequest",
		"id":                 "inv1",
		"subject":            "Planning",
		"meetingMessageType": "meetingRequest",
		"isAllDay":           false,
		"startDateTime":      M{"dateTime": "2026-12-17T21:00:00.0000000", "timeZone": "UTC"},
		"endDateTime":        M{"dateTime": "2026-12-17T21:30:00.0000000", "timeZone": "UTC"},
		"location":           M{"displayName": "Room 4"},
		"event": M{
			"id":             "ev1",
			"isAllDay":       false,
			"isCancelled":    false,
			"start":          M{"dateTime": "2026-12-17T21:00:00.0000000", "timeZone": "UTC"},
			"end":            M{"dateTime": "2026-12-17T21:30:00.0000000", "timeZone": "UTC"},
			"location":       M{"displayName": "Room 4", "locationType": "default"},
			"responseStatus": M{"response": "notResponded", "time": "0001-01-01T00:00:00Z"},
		},
	}
}

// getMessageReturning answers get_message's two requests: msg for the main
// one, and no headers for the $select=internetMessageHeaders one.
func getMessageReturning(msg M) graphtest.Handler {
	return func(r graphtest.Request) graphtest.Response {
		if r.Query.Get("$select") == "internetMessageHeaders" {
			return jsonOK(M{"id": msg["id"]})
		}
		return jsonOK(msg)
	}
}

func mainRequest(t *testing.T, f *graphtest.Fake) graphtest.Request {
	t.Helper()
	for _, r := range f.Requests {
		if r.Query.Get("$select") == "" {
			return r
		}
	}
	t.Fatalf("no main request in %+v", f.Requests)
	return graphtest.Request{}
}

func TestGetMessageMeetingRequest(t *testing.T) {
	cs, f := newSession(t, getMessageReturning(meetingRequest()))
	got := callJSON(t, cs, "get_message", M{"message_id": "inv1"})
	r := mainRequest(t, f)
	if r.Query.Get("$expand") != "microsoft.graph.eventMessage/event" {
		t.Fatalf("$expand %q", r.Query.Get("$expand"))
	}
	if p := r.Header.Get("Prefer"); !strings.Contains(p, `outlook.timezone="UTC"`) || !strings.Contains(p, `IdType="ImmutableId"`) {
		t.Fatalf("Prefer %q", p)
	}
	if got["meeting_message_type"] != "meetingRequest" {
		t.Fatalf("meeting_message_type %v", got["meeting_message_type"])
	}
	eq(t, "meeting", got["meeting"], M{
		"event_id":        "ev1",
		"start":           "2026-12-17T21:00:00Z",
		"end":             "2026-12-17T21:30:00Z",
		"is_all_day":      false,
		"location":        "Room 4",
		"response_status": "notResponded",
		"is_cancelled":    false,
		"is_recurring":    false,
	})
	if _, ok := got["body"]; ok {
		t.Fatal("body without include_body")
	}
}

// The meeting comes back whether or not the body is asked for.
func TestGetMessageMeetingWithBody(t *testing.T) {
	msg := meetingRequest()
	msg["body"] = M{"contentType": "html", "content": "<p>agenda</p>"}
	cs, _ := newSession(t, getMessageReturning(msg))
	got := callJSON(t, cs, "get_message", M{"message_id": "inv1", "include_body": true})
	if got["body"] != "<p>agenda</p>" || got["meeting"].(M)["event_id"] != "ev1" {
		t.Fatalf("got %v", got)
	}
}

func TestGetMessageMeetingCancelled(t *testing.T) {
	msg := meetingRequest()
	msg["@odata.type"] = "#microsoft.graph.eventMessage"
	msg["meetingMessageType"] = "meetingCancelled"
	ev := msg["event"].(M)
	ev["isCancelled"] = true
	ev["responseStatus"] = M{"response": "accepted", "time": "2026-12-14T15:38:30Z"}
	cs, _ := newSession(t, getMessageReturning(msg))
	got := callJSON(t, cs, "get_message", M{"message_id": "inv1"})
	if got["meeting_message_type"] != "meetingCancelled" {
		t.Fatalf("meeting_message_type %v", got["meeting_message_type"])
	}
	eq(t, "meeting", got["meeting"], M{
		"event_id":        "ev1",
		"start":           "2026-12-17T21:00:00Z",
		"end":             "2026-12-17T21:30:00Z",
		"is_all_day":      false,
		"location":        "Room 4",
		"response_status": "accepted",
		"is_cancelled":    true,
		"is_recurring":    false,
	})
}

// A cancellation whose event is already gone from the calendar still says
// it's cancelled, from the message type.
func TestGetMessageMeetingCancelledWithoutEvent(t *testing.T) {
	msg := meetingRequest()
	msg["@odata.type"] = "#microsoft.graph.eventMessage"
	msg["meetingMessageType"] = "meetingCancelled"
	msg["event"] = M{}
	cs, _ := newSession(t, getMessageReturning(msg))
	got := callJSON(t, cs, "get_message", M{"message_id": "inv1"})
	m := got["meeting"].(M)
	if m["event_id"] != nil || m["is_cancelled"] != true || m["response_status"] != nil {
		t.Fatalf("meeting %v", m)
	}
}

func TestGetMessageMeetingAllDay(t *testing.T) {
	msg := meetingRequest()
	msg["isAllDay"] = true
	ev := msg["event"].(M)
	ev["isAllDay"] = true
	ev["start"] = M{"dateTime": "2026-12-17T00:00:00.0000000", "timeZone": "UTC"}
	ev["end"] = M{"dateTime": "2026-12-18T00:00:00.0000000", "timeZone": "UTC"}
	ev["location"] = M{"displayName": ""}
	cs, _ := newSession(t, getMessageReturning(msg))
	got := callJSON(t, cs, "get_message", M{"message_id": "inv1"})
	eq(t, "meeting", got["meeting"], M{
		"event_id":        "ev1",
		"start":           "2026-12-17T00:00:00Z",
		"end":             "2026-12-18T00:00:00Z",
		"is_all_day":      true,
		"location":        nil,
		"response_status": "notResponded",
		"is_cancelled":    false,
		"is_recurring":    false,
	})
}

func TestGetMessageOrdinaryMailHasNoMeeting(t *testing.T) {
	cs, _ := newSession(t, getMessageReturning(M{"@odata.type": "#microsoft.graph.message", "id": "m1", "subject": "Lunch?"}))
	got := callJSON(t, cs, "get_message", M{"message_id": "m1"})
	for _, key := range []string{"meeting", "meeting_message_type"} {
		if v, ok := got[key]; !ok || v != nil {
			t.Fatalf("%s = %v (present %v), want null", key, v, ok)
		}
	}
}

// Graph has no linked event until Exchange processes the invite: event_id
// is null, and the time and place come from the message itself.
func TestGetMessageMeetingNoLinkedEvent(t *testing.T) {
	for name, event := range map[string]any{"absent": "absent", "null": nil, "empty": M{}} {
		t.Run(name, func(t *testing.T) {
			msg := meetingRequest()
			if event == "absent" {
				delete(msg, "event")
			} else {
				msg["event"] = event
			}
			cs, _ := newSession(t, getMessageReturning(msg))
			got := callJSON(t, cs, "get_message", M{"message_id": "inv1"})
			eq(t, "meeting", got["meeting"], M{
				"event_id":        nil,
				"start":           "2026-12-17T21:00:00Z",
				"end":             "2026-12-17T21:30:00Z",
				"is_all_day":      false,
				"location":        "Room 4",
				"response_status": nil,
				"is_cancelled":    false,
				"is_recurring":    false,
			})
		})
	}
}

func TestListMessagesMeetingMessageType(t *testing.T) {
	cs, _ := newSession(t, func(graphtest.Request) graphtest.Response {
		return jsonOK(M{"value": []any{
			M{"@odata.type": "#microsoft.graph.eventMessageRequest", "id": "inv1", "meetingMessageType": "meetingRequest"},
			M{"@odata.type": "#microsoft.graph.eventMessage", "id": "c1", "meetingMessageType": "meetingCancelled"},
			M{"@odata.type": "#microsoft.graph.eventMessageResponse", "id": "r1", "meetingMessageType": "meetingTenativelyAccepted"},
			M{"id": "m1", "subject": "Lunch?"},
		}})
	})
	got := callJSON(t, cs, "list_messages", nil)
	want := []any{"meetingRequest", "meetingCancelled", "meetingTenativelyAccepted", nil}
	for i, it := range got["items"].([]any) {
		item := it.(M)
		if v, ok := item["meeting_message_type"]; !ok || v != want[i] {
			t.Fatalf("item %d meeting_message_type %v (present %v), want %v", i, v, ok, want[i])
		}
		if _, ok := item["meeting"]; ok {
			t.Fatalf("item %d carries meeting; only get_message does", i)
		}
	}
}

// include_unsubscribe narrows the fields with $select, which drops
// meetingMessageType unless it's named through the eventMessage cast.
func TestListMessagesSelectKeepsMeetingType(t *testing.T) {
	cs, f := newSession(t, oneMessage)
	callJSON(t, cs, "list_messages", M{"include_unsubscribe": true})
	if sel := f.Last().Query.Get("$select"); !strings.HasSuffix(sel, ",microsoft.graph.eventMessage/meetingMessageType") {
		t.Fatalf("$select %q", sel)
	}
	callJSON(t, cs, "search_messages", M{"query": "x", "include_unsubscribe": true})
	if sel := f.Last().Query.Get("$select"); !strings.HasSuffix(sel, ",microsoft.graph.eventMessage/meetingMessageType") {
		t.Fatalf("search $select %q", sel)
	}
}

func TestDeltaMessagesMeetingMessageType(t *testing.T) {
	invite := fullDelta("inv1")
	invite["@odata.type"] = "#microsoft.graph.eventMessageRequest"
	invite["meetingMessageType"] = "meetingRequest"
	cancel := fullDelta("c1")
	cancel["@odata.type"] = "#microsoft.graph.eventMessage"
	cancel["meetingMessageType"] = "meetingCancelled"
	cs, f := newSession(t, func(graphtest.Request) graphtest.Response {
		return jsonOK(M{"@odata.deltaLink": deltaFinal, "value": []any{invite, cancel, fullDelta("m1")}})
	})
	got := callJSON(t, cs, "delta_messages", nil)
	if len(f.Requests) != 1 {
		t.Fatalf("%d requests, want just the delta page", len(f.Requests))
	}
	if sel := f.Last().Query.Get("$select"); !strings.HasSuffix(sel, ",microsoft.graph.eventMessage/meetingMessageType") {
		t.Fatalf("$select %q", sel)
	}
	want := []any{"meetingRequest", "meetingCancelled", nil}
	for i, it := range got["messages"].([]any) {
		if v, ok := it.(M)["meeting_message_type"]; !ok || v != want[i] {
			t.Fatalf("message %d meeting_message_type %v (present %v), want %v", i, v, ok, want[i])
		}
	}
}

// A cursor from before 0.10.0 carries a $select without meetingMessageType.
// An event message from it is fetched again with the new $select.
func TestDeltaMessagesFillsMeetingTypeFromOldCursor(t *testing.T) {
	stale := fullDelta("r1")
	stale["@odata.type"] = "#microsoft.graph.eventMessageResponse"
	fresh := fullDelta("r1")
	fresh["@odata.type"] = "#microsoft.graph.eventMessageResponse"
	fresh["meetingMessageType"] = "meetingAccepted"
	cs, f := newSession(t, func(r graphtest.Request) graphtest.Response {
		if r.Path == "/me/messages/r1" {
			return jsonOK(fresh)
		}
		return jsonOK(M{"@odata.deltaLink": deltaFinal, "value": []any{stale, fullDelta("m1")}})
	})
	got := callJSON(t, cs, "delta_messages", M{"cursor": deltaNext})
	if len(f.Requests) != 2 || f.Requests[1].Path != "/me/messages/r1" {
		t.Fatalf("requests %+v", f.Requests)
	}
	if sel := f.Requests[1].Query.Get("$select"); !strings.Contains(sel, "microsoft.graph.eventMessage/meetingMessageType") {
		t.Fatalf("fill-in $select %q", sel)
	}
	msgs := got["messages"].([]any)
	if msgs[0].(M)["meeting_message_type"] != "meetingAccepted" || msgs[1].(M)["meeting_message_type"] != nil {
		t.Fatalf("messages %v", msgs)
	}
}

// For a series master, Graph's start and end are the first occurrence's, so
// is_recurring tells a client not to read them as the meeting being over.
func TestGetMessageMeetingSeriesMaster(t *testing.T) {
	msg := meetingRequest()
	ev := msg["event"].(M)
	ev["type"] = "seriesMaster"
	ev["start"] = M{"dateTime": "2026-01-06T17:00:00.0000000", "timeZone": "UTC"}
	ev["end"] = M{"dateTime": "2026-01-06T17:30:00.0000000", "timeZone": "UTC"}
	cs, _ := newSession(t, getMessageReturning(msg))
	got := callJSON(t, cs, "get_message", M{"message_id": "inv1"})
	eq(t, "meeting", got["meeting"], M{
		"event_id":        "ev1",
		"start":           "2026-01-06T17:00:00Z",
		"end":             "2026-01-06T17:30:00Z",
		"is_all_day":      false,
		"location":        "Room 4",
		"response_status": "notResponded",
		"is_cancelled":    false,
		"is_recurring":    true,
	})
}

// Only a series master counts: an occurrence or exception is one meeting.
func TestGetMessageMeetingNotRecurring(t *testing.T) {
	for _, typ := range []any{"singleInstance", "occurrence", "exception", nil} {
		msg := meetingRequest()
		msg["event"].(M)["type"] = typ
		cs, _ := newSession(t, getMessageReturning(msg))
		got := callJSON(t, cs, "get_message", M{"message_id": "inv1"})
		if v, ok := got["meeting"].(M)["is_recurring"]; !ok || v != false {
			t.Fatalf("type %v: is_recurring %v (present %v)", typ, v, ok)
		}
	}
}
