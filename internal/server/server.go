// Package server assembles the MCP server: instructions plus every tool.
package server

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/timfurlong/msgraph-mcp/internal/graph"
	"github.com/timfurlong/msgraph-mcp/internal/tools"
)

// Instructions is sent to clients at initialize.
const Instructions = `Microsoft Outlook (mail + calendar) and Microsoft Teams (read-only) via Microsoft Graph.

This server acts as the signed-in user (delegated auth). All tools that
touch a mailbox or calendar accept an optional ` + "`mailbox`" + ` argument (email
or user ID) to target shared mailboxes/calendars; omit it to use the
signed-in user's own mailbox.

Teams tools are read-only and act as the signed-in user: list_chats,
list_chat_messages, list_joined_teams, list_channels, list_channel_messages,
list_message_replies, and download_hosted_content. They take no ` + "`mailbox`" + `
argument (delegated auth reads only your own chats; channel messages are
team-scoped).

Downloads: download_attachment and download_hosted_content return
PNG/JPEG/GIF/WebP content as a native MCP image block (viewable directly,
no base64 decoding needed). Pass ` + "`save_path`" + ` (a file path, or an existing
directory) to write the bytes to disk and get back {path, content_type,
size_bytes} instead — use that for non-image content or when you want a
file on disk. Other content without ` + "`save_path`" + ` still returns base64.

Unsubscribing: get_message returns ` + "`unsubscribe`" + `, the message's
List-Unsubscribe options (mailto: entries, web URLs, and whether one-click
works), or null when it has none. list_messages and search_messages add it
with ` + "`include_unsubscribe=true`" + `. unsubscribe_message (or
batch_unsubscribe_messages, up to 100 ids) acts on it: an RFC 8058
one-click POST to the sender when offered, else Graph's mailto unsubscribe.
Both contact the sender, so call them only when the user asked to
unsubscribe. Messages with no usable header need a browser.

Meeting messages: message items carry ` + "`meeting_message_type`" + ` (Graph's
meetingMessageType, such as meetingRequest or meetingCancelled), null for
ordinary mail. get_message also returns ` + "`meeting`" + `: the linked calendar
event's id, start and end (UTC), place, the user's answer, and whether it's
cancelled or a recurring series. Its ` + "`event_id`" + ` is what respond_to_event takes; answering an
invite emails the organizer, so do it only when the user asked.

Message ids are immutable: Graph is asked for them on every request, so a
message keeps its id when it moves between folders (archive, move).

Syncing a folder: delta_messages returns one page of changes at a time.
Start with ` + "`cursor`" + `=null, pass each returned ` + "`cursor`" + ` back, and stop when
` + "`complete`" + ` is true; keep that last cursor to fetch only later changes.
Messages that left the folder come back as ids in ` + "`removed`" + `. An error
starting with ` + "`delta_expired:`" + ` means the cursor is no longer valid: start
over with cursor=null. sent_in_conversation returns what the user sent in
a thread (Sent Items, with bodies).

Pagination: list/search tools accept ` + "`limit`" + ` (1-100, default 25) and
` + "`page_token`" + `. Pass the returned ` + "`next_page_token`" + ` back as ` + "`page_token`" + `
to fetch the next page.

Responses are trimmed by default. Pass ` + "`include_raw=true`" + ` to any tool
that returns objects to also get the full Graph payload.`

// New returns the server with every tool registered.
func New(g *graph.Client, version string) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "msgraph-mcp", Version: version}, &mcp.ServerOptions{Instructions: Instructions})
	tools.Register(s, g)
	return s
}
