# MSGraph MCP

<!-- mcp-name: io.github.timfurlong/msgraph-mcp -->

[![Release](https://img.shields.io/github/v/release/timfurlong/msgraph-mcp)](https://github.com/timfurlong/msgraph-mcp/releases)
[![CI](https://github.com/timfurlong/msgraph-mcp/actions/workflows/ci.yml/badge.svg)](https://github.com/timfurlong/msgraph-mcp/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](https://github.com/timfurlong/msgraph-mcp/blob/main/LICENSE)

A Model Context Protocol (MCP) server for **Microsoft Graph**. It exposes Microsoft Outlook **mail** and **calendar**, plus read-only Microsoft **Teams** message history, to AI agents. It acts as the signed-in user, using delegated permissions and MSAL device code flow, so it can only reach what that user can reach.

It's a single Go binary with no runtime to install, small enough that running one copy per agent session is cheap (see Memory below).

## Install

You need an Entra (Azure AD) app registration. It takes about ten minutes and may need an administrator, so do that first: see the Entra setup section below.

Download the archive for your platform from the [latest release](https://github.com/timfurlong/msgraph-mcp/releases/latest), unpack it, and put `msgraph-mcp` somewhere on your `PATH`. Or build it with Go 1.26 or later:

```bash
go install github.com/timfurlong/msgraph-mcp@latest
```

On macOS, a downloaded binary isn't signed, so Gatekeeper may refuse to run it. Clear the quarantine flag once, or use `go install`, which builds locally and isn't affected:

```bash
xattr -d com.apple.quarantine /path/to/msgraph-mcp
```

The release also carries `msgraph-mcp.mcpb`, an MCP bundle that Claude Desktop installs directly (it asks for the client and tenant IDs).

### The Python version

Versions up to 0.5.4 were Python, published on PyPI as [`msgraph-mcp-server`](https://pypi.org/project/msgraph-mcp-server/). 0.5.4 is the last Python release and stays installable there; new versions ship only as this Go binary. The tools, their arguments and their output are the same, so switching is a change of command plus the one-line `login` difference below.

## Setup

**1. Set your Entra app credentials.** Put them in `~/.msgraph-mcp/.env`, which every launch reads, so MCP host configs don't need to carry them:

```bash
mkdir -p ~/.msgraph-mcp && chmod 700 ~/.msgraph-mcp
cat > ~/.msgraph-mcp/.env <<'ENV'
MSGRAPH_MCP_CLIENT_ID=<your app's client ID>
MSGRAPH_MCP_TENANT_ID=<your tenant ID>
ENV
chmod 600 ~/.msgraph-mcp/.env
```

The process environment and a `.env` in the working directory also work, and win over `~/.msgraph-mcp/.env` in that order. `MSGRAPH_MCP_TOKEN_CACHE_PATH` optionally overrides the token cache location.

**2. Sign in once.** This prints a URL and a code; visit the URL and enter the code. No client secret is involved or stored.

```bash
msgraph-mcp login
```

A token cache is written to `~/.msgraph-mcp/token_cache.bin`. A cache written by the Python version works as-is, so upgrading doesn't need a new sign-in.

**3. Wire the server into your MCP host.**

Claude Code:

```bash
claude mcp add msgraph -s user -- msgraph-mcp
```

Any other host, over stdio:

```json
{
  "mcpServers": {
    "msgraph": {
      "command": "/path/to/msgraph-mcp",
      "args": []
    }
  }
}
```

## Entra setup

The app registration requires:

- **Account type:** single tenant (multi-tenant works too; set `MSGRAPH_MCP_TENANT_ID` to `common`, `organizations`, or `consumers`)
- **Redirect URI (public client):** `https://login.microsoftonline.com/common/oauth2/nativeclient`
- **Allow public client flows:** Yes, under Authentication → Advanced settings. Device code flow fails without it.
- **Delegated permissions** (Microsoft Graph):
  - Mail: `Mail.ReadWrite`, `Mail.ReadWrite.Shared`, `Mail.Send`
  - Rules: `MailboxSettings.ReadWrite` (Graph requires this for the `messageRules` endpoints)
  - Calendar: `Calendars.ReadWrite`, `Calendars.ReadWrite.Shared`
  - Identity: `User.Read`
  - Teams: `Chat.Read`, `Team.ReadBasic.All`, `Channel.ReadBasic.All`, `ChannelMessage.Read.All`

`ChannelMessage.Read.All` always needs tenant admin consent, and the `*.Shared` permissions may need it depending on your tenant.

> **The scope list is all-or-nothing.** Sign-in requests every scope at once, so without admin consent for `ChannelMessage.Read.All` the login fails outright and mail and calendar are unavailable too. For the same reason, adding scopes later means re-running `msgraph-mcp login`; until you do, *every* tool fails with the not-authenticated error, not just the ones needing the new scope.

## Tools

| Group          | Tools                                                                                                                                                  |
| -------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Util           | `whoami`                                                                                                                                               |
| Mail — read    | `list_messages`, `search_messages`, `get_message`, `list_attachments`, `download_attachment`                                                           |
| Mail — sync    | `delta_messages`, `sent_in_conversation`                                                                                                               |
| Mail — write   | `send_message`, `create_draft`, `reply_message`, `reply_all_message`, `forward_message`, `update_message`, `delete_message`                            |
| Mail — folders | `list_folders`, `create_folder`, `update_folder`, `delete_folder`, `move_message`                                                                      |
| Mail — actions | `archive_message`, `mark_read`, `mark_unread`, `flag_message`, `unflag_message`                                                                        |
| Mail — batch   | `batch_archive_messages`, `batch_move_messages`, `batch_mark_read`, `batch_mark_unread`, `batch_flag_messages`, `batch_unflag_messages`                |
| Mail — unsubscribe | `unsubscribe_message`, `batch_unsubscribe_messages`                                                                                                |
| Mail — rules   | `list_rules`, `get_rule`, `create_rule`, `update_rule`, `delete_rule`                                                                                  |
| Calendar       | `list_calendars`, `list_events`, `get_event`, `create_event`, `update_event`, `delete_event`, `cancel_event`, `respond_to_event`, `find_meeting_times` |
| Teams (read)   | `list_chats`, `list_chat_messages`, `list_joined_teams`, `list_channels`, `list_channel_messages`, `list_message_replies`, `download_hosted_content`      |

Behavior shared across tools:

- **Trimmed responses.** Results are reshaped for agents, and message and event bodies are replaced by a short `snippet`. Pass `include_body=true` to `get_message`, `list_chat_messages`, `list_channel_messages`, or `list_message_replies` for the full body, which for Teams is also what surfaces Adaptive Card content. Pass `include_raw=true` to any tool returning a Graph object to get Graph's JSON for that object alongside the trimmed one; the `batch_*` tools return per-message status only and do not accept it.
- **Other mailboxes.** Every mail and calendar tool takes an optional `mailbox` (email or user ID) to target a shared or delegated mailbox. Omit it for your own. Teams tools are read-only, cover only your own chats, and take no `mailbox`.
- **Pagination.** List and search tools take `limit` (1-100, default 25) and `page_token`, except `list_channel_messages` and `list_message_replies`, which Graph caps at 50. `list_folders`, `list_rules`, `list_attachments`, and `list_calendars` return the whole collection and take neither. On `list_joined_teams` and `list_channels`, `limit` is applied after fetching because Graph rejects `$top` there, so it saves tokens rather than round-trips.
- **Batch actions.** The `batch_*` tools apply one action to up to 1000 messages via Graph's `$batch` endpoint, returning a per-message result plus a `{total, succeeded, failed}` summary.
- **Inline images.** `list_attachments` items carry `content_id`, the attachment's Content-ID with any surrounding `<>` removed (`null` when it has none). HTML bodies reference inline images as `cid:<content_id>`, so a client can match each `<img>` to its attachment without `include_raw`.
- **Downloads.** `download_attachment` and `download_hosted_content` return images as native MCP image blocks the agent can view. Pass `save_path` (a file, or an existing directory) to write bytes to disk and get back a path instead. `download_attachment` also reads attached Outlook items (a forwarded email, a wrapped invite): it returns the item's MIME or iCalendar text plus its key fields, or saves it as a `.eml`/`.ics`/`.vcf` file. Reference attachments (links to OneDrive or SharePoint files) have no content to download and return an error saying so.
- **Unsubscribing.** `get_message` returns `unsubscribe`: the mailto and web entries of the message's `List-Unsubscribe` header, and `one_click`, whether its first https entry takes an [RFC 8058](https://www.rfc-editor.org/rfc/rfc8058) one-click POST. It's `null` when there's no header. `list_messages` and `search_messages` add the same field with `include_unsubscribe=true` (off by default, since it makes Graph return every message's headers). `unsubscribe_message` acts on it: by default it sends the one-click POST (body `List-Unsubscribe=One-Click`, no cookies or credentials) from the machine running the server, and otherwise, or if that POST fails, calls Graph's beta [`message: unsubscribe`](https://learn.microsoft.com/en-us/graph/api/message-unsubscribe?view=graph-rest-beta) action, which mails the first `mailto:` entry from your mailbox and moves the message to Deleted Items. Pass `method` to pick one. The one-click POST only goes to public https addresses and doesn't follow redirects. `batch_unsubscribe_messages` does the same for up to 100 messages, a few at a time rather than through `$batch`. A message whose header has only web links without one-click, or none at all, returns an error: those need a browser.
- **Meeting messages.** Items from `list_messages`, `search_messages`, `get_message`, `delta_messages` and `sent_in_conversation` carry `meeting_message_type`: Graph's [`meetingMessageType`](https://learn.microsoft.com/en-us/graph/api/resources/eventmessage) for invites, cancellations and responses (`meetingRequest`, `meetingCancelled`, `meetingAccepted`, `meetingTenativelyAccepted` in Graph's own spelling, `meetingDeclined`), and `null` for ordinary mail. `get_message` also returns `meeting`, `null` for ordinary mail and otherwise `{event_id, start, end, is_all_day, location, response_status, is_cancelled, is_recurring}` for the calendar event behind the message, read with Graph's `$expand=microsoft.graph.eventMessage/event`. `start` and `end` are UTC instants; an all-day event's are its dates at `00:00Z`, `end` exclusive. `response_status` is your answer on the event (`none`, `notResponded`, `accepted`, `tentativelyAccepted`, `declined`, `organizer`), and `is_cancelled` is true when the event is cancelled or the message is a cancellation. `is_recurring` is true when the event is a recurring series (Graph's `seriesMaster`), whose `start` and `end` are the first occurrence's, so they can be in the past for an ongoing series. `event_id` is the id `respond_to_event` takes. When Graph has no linked event yet (Exchange hasn't processed the invite) or it was removed, `event_id` and `response_status` are `null`, `is_recurring` is `false`, and the rest comes from the message itself.
- **Retries.** A request Graph throttles (429) is sent again after its `Retry-After`, whatever the tool. A read that gets a 503 or 504, or loses its connection, is retried too. A write isn't, since Graph may already have acted on it (a gateway timeout can come after the mail went out or the invite was answered), so a write that fails that way may still have happened: check before repeating it.
- **Immutable ids.** Every request, including each `$batch` sub-request, sends Graph's `Prefer: IdType="ImmutableId"`, so a message keeps its id when it's moved or archived (it changes only if the message leaves the mailbox, such as moving to an archive mailbox). Ids saved from a version before 0.8.0 are in Graph's regular format: Graph still accepts them as input, but they won't equal the ids returned now.
- **Syncing a folder.** `delta_messages` runs a Graph [delta query](https://learn.microsoft.com/en-us/graph/delta-query-messages) on a folder's messages, one page per call: `{"messages": [...], "removed": [id, ...], "cursor": str, "complete": bool}`. Start with `cursor=null` and pass each returned `cursor` back. While `complete` is false the cursor is the round's `@odata.nextLink`; once it's true the cursor is the `@odata.deltaLink`, which later returns only what changed since. Messages carry the trimmed fields without the body (`body_type` is `null`), and those that left the folder come back as ids in `removed`. A cursor saved before 0.10.0 keeps working: event messages it returns are fetched again so they carry `meeting_message_type`. A cursor Graph no longer accepts (HTTP 410, `syncStateNotFound`, `resyncRequired`, or a token Graph calls badly formed) is a tool error starting with `delta_expired:`; start a new round. `page_size` (1-1000, default 100) sets Graph's `odata.maxpagesize`.
- **What you sent in a thread.** `sent_in_conversation` returns the Sent Items messages with a given `conversation_id`, newest first and with bodies (at most 200).
- **Finding mail.** `list_messages` defaults to the inbox; pass `folder_id` for another folder, `unread_only=true`, or a raw OData `filter` for predicates KQL cannot express. `search_messages` takes plain text or KQL and quotes it for Graph's `$search`, so `budget review`, `"weekly report"` and `from:alice subject:"report"` all work as written.

Outgoing attachments are capped at 3 MB total per message; chunked upload is not supported. SharePoint-backed Teams file attachments cannot be downloaded, only inline hosted content.

## Memory

MCP hosts such as Claude Code start their own copy of each stdio server per session, so the size of one copy is what adds up. Measured on 2026-11-20 on an Apple Silicon MacBook Pro with macOS `footprint <pid>` (cross-checked with `top`'s MEM column), against a real mailbox:

| Version | Idle, after connecting | After `list_messages` (25 messages) |
| --- | --- | --- |
| Go (this version) | 11 MB | 15 MB |
| Python 0.5.4, launched with `uv run` | 85 MB (74 MB Python + 11 MB `uv`) | 122 MB (111 MB Python + 11 MB `uv`) |

## Security

The token cache holds your **refresh token**, which can mint access tokens for your mail, calendar, and Teams data. Treat the file as a credential. It lives at `~/.msgraph-mcp/token_cache.bin` with mode `0600` inside a `0700` directory.

To revoke access, or to switch accounts, delete the cache and sign in again:

```bash
rm -f ~/.msgraph-mcp/token_cache.bin ~/.outlook-mcp/token_cache.bin
```

The second path matters if you ever ran this server under its former name `outlook-mcp`: that cache is still used as a fallback when the current one is absent, so deleting only the first file leaves a working refresh token on disk. To revoke fully, also remove the app at https://account.microsoft.com or in your organization's identity portal.

## Troubleshooting

- **`Not authenticated. Run msgraph-mcp login`**: run `msgraph-mcp login`. If it recurs immediately, a requested scope has not been consented yet; see the note under Entra setup.
- **`Token refresh failed: Microsoft sign-in answered HTTP 5xx/429`**: Microsoft's sign-in service had a temporary problem refreshing the access token. The sign-in is still good; the server retries a few times, and a later call usually works. No `login` needed.
- **`Missing required env var`**: set it in `~/.msgraph-mcp/.env`, a `.env` in the working directory, or your MCP host's env config.
- **`Graph API 403: ErrorAccessDenied`**: the Entra app is missing a delegated permission, or it needs admin consent. Check the list above, then re-consent and sign in again.
- **`Graph API 400: BadRequest — Syntax error`** from `search_messages` — the query is KQL, which the tool quotes and escapes for Graph. Double quotes inside it mark exact phrases (`"weekly report"`), a fielded form needs a value after the colon (`from:alice`), and operators (`AND`, `OR`, `NOT`) go in uppercase between terms. For predicates KQL cannot express, use `list_messages` with `filter=`.
- **The host starts the server but lists no tools**: confirm it launches `msgraph-mcp` over stdio and can find that binary (an absolute path avoids `PATH` surprises).

## Development

See [CONTRIBUTING.md](https://github.com/timfurlong/msgraph-mcp/blob/main/CONTRIBUTING.md).
