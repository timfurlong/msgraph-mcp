package trim

import (
	"strings"
	"time"
)

// MeetingTypeField names meetingMessageType in a $select. The property
// belongs to eventMessage, a type derived from message, so a $select on a
// message collection names it through the type cast: Graph refuses the bare
// name (400, "Could not find a property named 'meetingMessageType'"), on
// delta too (tested 2026-12-14). Ordinary messages just don't carry it.
const MeetingTypeField = "microsoft.graph.eventMessage/meetingMessageType"

// eventMessagePrefix starts the @odata.type of eventMessage and its derived
// eventMessageRequest and eventMessageResponse.
const eventMessagePrefix = "#microsoft.graph.eventMessage"

// IsEventMessage reports whether a Graph message is a meeting message (an
// invite, cancellation or response), by its @odata.type.
func IsEventMessage(raw M) bool {
	return strings.HasPrefix(str(raw["@odata.type"]), eventMessagePrefix)
}

// MeetingMessageType is Graph's meetingMessageType, passed through as Graph
// spells it (meetingTenativelyAccepted included), or nil for ordinary mail.
// When the property wasn't returned, an eventMessageRequest is still known
// to be a meetingRequest.
func MeetingMessageType(raw M) any {
	if s := str(raw["meetingMessageType"]); s != "" {
		return s
	}
	if str(raw["@odata.type"]) == eventMessagePrefix+"Request" {
		return "meetingRequest"
	}
	return nil
}

// Meeting summarizes an event message read with
// $expand=microsoft.graph.eventMessage/event: the linked calendar event's
// id, time, place, the user's answer, whether it's cancelled and whether
// it's a recurring series. It's nil for ordinary mail. Without a linked
// event (Exchange hasn't processed the invite yet, or the event is gone),
// event_id and response_status are nil, is_recurring is false, and the
// time and place come from the message's own fields.
//
// For a series master, Graph's start and end are the first occurrence's,
// which can be long past for an ongoing series: is_recurring says so.
func Meeting(raw M) any {
	if !IsEventMessage(raw) {
		return nil
	}
	cancelled := MeetingMessageType(raw) == "meetingCancelled"
	ev := obj(raw["event"])
	if id := str(ev["id"]); id != "" {
		allDay := truthy(ev["isAllDay"])
		var response any
		if r := str(obj(ev["responseStatus"])["response"]); r != "" {
			response = r
		}
		return M{
			"event_id":        id,
			"start":           instant(ev["start"], allDay),
			"end":             instant(ev["end"], allDay),
			"is_all_day":      allDay,
			"location":        placeName(ev["location"]),
			"response_status": response,
			"is_cancelled":    cancelled || truthy(ev["isCancelled"]),
			"is_recurring":    str(ev["type"]) == "seriesMaster",
		}
	}
	allDay := truthy(raw["isAllDay"])
	return M{
		"event_id":        nil,
		"start":           instant(raw["startDateTime"], allDay),
		"end":             instant(raw["endDateTime"], allDay),
		"is_all_day":      allDay,
		"location":        placeName(raw["location"]),
		"response_status": nil,
		"is_cancelled":    cancelled,
		"is_recurring":    false,
	}
}

func placeName(v any) any {
	if s := strings.TrimSpace(str(obj(v)["displayName"])); s != "" {
		return s
	}
	return nil
}

// instant turns a Graph dateTimeTimeZone into an RFC 3339 UTC instant, or
// nil when it can't. An all-day event's dates are midnight in whatever zone
// Graph reports, so they come back as that calendar date at 00:00Z, keeping
// the date from shifting.
func instant(v any, allDay bool) any {
	d := obj(v)
	s := str(d["dateTime"])
	if len(s) < len("2006-01-02") {
		return nil
	}
	if allDay {
		return s[:len("2006-01-02")] + "T00:00:00Z"
	}
	loc := time.UTC
	switch tz := str(d["timeZone"]); tz {
	case "", "UTC", "Etc/UTC", "GMT":
	default:
		// get_message asks for UTC (Prefer: outlook.timezone), so this is
		// only a fallback. Windows zone names don't load and give nil.
		l, err := time.LoadLocation(tz)
		if err != nil {
			return nil
		}
		loc = l
	}
	// Graph writes seven fractional digits; Go's parser accepts any number
	// after the seconds.
	t, err := time.ParseInLocation("2006-01-02T15:04:05", s, loc)
	if err != nil {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}
