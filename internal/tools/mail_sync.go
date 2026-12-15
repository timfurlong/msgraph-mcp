package tools

import (
	"context"
	"errors"
	"net/url"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/timfurlong/msgraph-mcp/internal/graph"
	"github.com/timfurlong/msgraph-mcp/internal/trim"
)

// deltaFields is what delta_messages asks Graph for: every field the trimmed
// message carries except the body, whose size would swamp a sync page. Its
// absence means body_type isn't known, so delta items report it as null.
// meetingMessageType is named through the eventMessage cast, which Graph's
// delta accepts (tested 2026-12-14).
const deltaFields = "id,subject,from,sender,toRecipients,ccRecipients,receivedDateTime," +
	"sentDateTime,bodyPreview,isRead,isDraft,hasAttachments,importance,flag,categories," +
	"conversationId,webLink,parentFolderId,inferenceClassification," + trim.MeetingTypeField

// fullDeltaKey is a property Graph returns on a message's full delta
// representation. An entry without it is a partial update, which
// delta_messages fills in with a GET.
const fullDeltaKey = "receivedDateTime"

const (
	maxDeltaPageSize      = 1000
	maxSentInConversation = 200
)

type deltaMessagesIn struct {
	Folder   string  `json:"folder"`
	Cursor   *string `json:"cursor"`
	PageSize int     `json:"page_size"`
	Mailbox  *string `json:"mailbox"`
}

type sentInConversationIn struct {
	ConversationID string  `json:"conversation_id"`
	Mailbox        *string `json:"mailbox"`
}

// deltaExpiredCodes are the Graph error codes meaning a delta cursor can't be
// resumed and the caller has to start a new round. Compared case-insensitively.
var deltaExpiredCodes = map[string]bool{
	"syncstatenotfound":         true,
	"resyncrequired":            true,
	"syncstateinvalid":          true,
	"errorinvalidsyncstatedata": true,
}

// deltaError turns an expired or invalid delta cursor into an error whose text
// starts with "delta_expired:", so a sync loop can tell it from a transient
// failure and restart the round. Graph answers a cursor whose token it can't
// read with 400 BadRequest "Badly formed token." (tested 2026-12-10), so a
// 400 about the token counts too when a cursor was given. Other errors pass
// through unchanged.
func deltaError(err error, withCursor bool) error {
	var api *graph.APIError
	if !errors.As(err, &api) {
		return err
	}
	badToken := withCursor && api.Status == 400 && strings.Contains(strings.ToLower(api.Message), "token")
	if api.Status == 410 || deltaExpiredCodes[strings.ToLower(api.Code)] || badToken {
		return errors.New("delta_expired: the delta cursor is expired or invalid; start a new round with cursor=null. (" + api.Error() + ")")
	}
	return err
}

// deltaCursor checks a cursor is a Graph messages delta link, so a cursor
// can't send the bearer token elsewhere or turn this tool into a general GET.
// It also returns the link's mailbox root ("/me" or "/users/{id}", escaped),
// for requests that go with the round.
func deltaCursor(cursor string) (root string, err error) {
	u, err := url.Parse(cursor)
	if err != nil {
		return "", graph.Invalid("Invalid cursor: %v", err)
	}
	if u.Scheme != "https" || u.Hostname() != "graph.microsoft.com" {
		return "", graph.Invalid("Invalid cursor: must be an @odata.nextLink or @odata.deltaLink from delta_messages (an https://graph.microsoft.com URL)")
	}
	path := u.EscapedPath()
	lower := strings.ToLower(path)
	folders := strings.Index(lower, "/mailfolders")
	if folders < 0 || (!strings.HasSuffix(lower, "/messages/delta") && !strings.HasSuffix(lower, "/messages/microsoft.graph.delta()")) {
		return "", graph.Invalid("Invalid cursor: not a messages delta link")
	}
	// The path starts with the API version ("/v1.0").
	root = path[:folders]
	if slash := strings.Index(root[1:], "/"); slash >= 0 {
		root = root[slash+1:]
	}
	if root != "/me" && !strings.HasPrefix(root, "/users/") {
		return "", graph.Invalid("Invalid cursor: not a messages delta link")
	}
	return root, nil
}

// needsFetch reports whether a delta entry lacks fields delta_messages
// returns: a partial update, or an event message without meetingMessageType
// (a cursor started before 0.10.0 keeps that round's older $select).
func needsFetch(m M) bool {
	if _, full := m[fullDeltaKey]; !full {
		return true
	}
	_, typed := m["meetingMessageType"]
	return trim.IsEventMessage(m) && !typed
}

// deltaItem trims one delta entry. body_type is null because the body isn't
// selected.
func deltaItem(m M) M {
	t := trim.Message(m, false, false)
	t["body_type"] = nil
	return t
}

func registerMailSync(s *mcp.Server, g *graph.Client) {
	add(s, "delta_messages", func(ctx context.Context, in deltaMessagesIn) (any, error) {
		if in.PageSize < 1 || in.PageSize > maxDeltaPageSize {
			return nil, graph.Invalid("page_size must be an integer in 1..%d (got %d)", maxDeltaPageSize, in.PageSize)
		}
		var target, root string
		var q url.Values
		if in.Cursor != nil && *in.Cursor != "" {
			var err error
			if root, err = deltaCursor(*in.Cursor); err != nil {
				return nil, err
			}
			target = *in.Cursor
		} else {
			if strings.TrimSpace(in.Folder) == "" {
				return nil, graph.Invalid("`folder` is required")
			}
			root = graph.Root(in.Mailbox)
			target = root + "/mailFolders/" + seg(in.Folder) + "/messages/delta"
			q = url.Values{"$select": {deltaFields}}
		}
		pageSize := "odata.maxpagesize=" + itoa(in.PageSize)
		resp, err := g.DoPrefer(ctx, "GET", target, q, nil, pageSize)
		if err != nil {
			return nil, deltaError(err, q == nil)
		}

		messages := []any{}
		removed := []any{}
		for _, m := range items(resp) {
			id, _ := m["id"].(string)
			if _, gone := m["@removed"]; gone {
				removed = append(removed, id)
				continue
			}
			if needsFetch(m) && id != "" {
				// Graph may describe an update by its changed properties
				// alone; a trimmed message built from that would read
				// missing fields as false or empty. Fetch the whole thing.
				got, err := g.Do(ctx, "GET", root+"/messages/"+seg(id), url.Values{"$select": {deltaFields}}, nil)
				if graph.IsStatus(err, 404) {
					removed = append(removed, id)
					continue
				}
				if err != nil {
					return nil, err
				}
				m = got
			}
			messages = append(messages, deltaItem(m))
		}

		cursor, _ := resp["@odata.nextLink"].(string)
		complete := false
		if cursor == "" {
			cursor, _ = resp["@odata.deltaLink"].(string)
			complete = cursor != ""
		}
		if cursor == "" {
			return nil, &graph.APIError{Status: 200, Code: "InvalidResponse", Message: "delta reply had neither @odata.nextLink nor @odata.deltaLink"}
		}
		return M{"messages": messages, "removed": removed, "cursor": cursor, "complete": complete}, nil
	})

	add(s, "sent_in_conversation", func(ctx context.Context, in sentInConversationIn) (any, error) {
		if strings.TrimSpace(in.ConversationID) == "" {
			return nil, graph.Invalid("`conversation_id` is required")
		}
		// A thread's sent mail is small, so fetch all of it (up to the cap)
		// and sort here by sent time, newest first.
		q := url.Values{
			"$filter": {"conversationId eq '" + strings.ReplaceAll(in.ConversationID, "'", "''") + "'"},
			"$top":    {"50"},
		}
		path := graph.Root(in.Mailbox) + "/mailFolders/sentitems/messages"
		var all []M
		for {
			resp, err := g.Do(ctx, "GET", path, q, nil)
			if err != nil {
				return nil, err
			}
			all = append(all, items(resp)...)
			link, _ := resp["@odata.nextLink"].(string)
			if link == "" || len(all) >= maxSentInConversation {
				break
			}
			// The nextLink carries the filter itself.
			path, q = link, nil
		}
		sort.SliceStable(all, func(i, j int) bool { return sentTime(all[i]) > sentTime(all[j]) })
		if len(all) > maxSentInConversation {
			all = all[:maxSentInConversation]
		}
		out := []any{}
		for _, m := range all {
			out = append(out, trim.Message(m, true, false))
		}
		return M{"items": out}, nil
	})
}

// sentTime is a message's sent time (else received time) as an ISO 8601 UTC
// string, which sorts lexically.
func sentTime(m M) string {
	if s, _ := m["sentDateTime"].(string); s != "" {
		return s
	}
	s, _ := m["receivedDateTime"].(string)
	return s
}
