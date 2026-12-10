// Package live runs the real binary against the signed-in mailbox. It's
// skipped unless MSGRAPH_MCP_INTEGRATION=1. It only reads, plus one draft
// that it creates and deletes; it never sends anything. It logs no message
// content.
package live

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func session(t *testing.T) *mcp.ClientSession {
	t.Helper()
	if os.Getenv("MSGRAPH_MCP_INTEGRATION") != "1" {
		t.Skip("set MSGRAPH_MCP_INTEGRATION=1 to run against the signed-in mailbox")
	}
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "..", "..")
	bin := filepath.Join(t.TempDir(), "msgraph-mcp")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	cmd := exec.Command(bin)
	cmd.Dir = t.TempDir() // config comes from the env or ~/.msgraph-mcp/.env
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "live"}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) map[string]any {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if res.IsError {
		t.Fatalf("%s returned an error: %s", name, text)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("%s: not JSON", name)
	}
	return out
}

func list(t *testing.T, out map[string]any) []any {
	t.Helper()
	items, ok := out["items"].([]any)
	if !ok {
		t.Fatal("no items list")
	}
	if _, ok := out["next_page_token"]; !ok {
		t.Fatal("no next_page_token key")
	}
	return items
}

func TestLiveReads(t *testing.T) {
	cs := session(t)

	me := call(t, cs, "whoami", map[string]any{})
	if me["id"] == nil {
		t.Fatal("whoami: no id")
	}

	first := call(t, cs, "list_messages", map[string]any{"limit": 5})
	msgs := list(t, first)
	if len(msgs) == 0 {
		t.Fatal("inbox is empty")
	}
	if tok, ok := first["next_page_token"].(string); ok {
		list(t, call(t, cs, "list_messages", map[string]any{"limit": 5, "page_token": tok}))
	}
	id := msgs[0].(map[string]any)["id"].(string)
	got := call(t, cs, "get_message", map[string]any{"message_id": id, "include_body": true})
	if _, ok := got["body"]; !ok || got["id"] != id {
		t.Fatal("get_message: no body or wrong id")
	}

	list(t, call(t, cs, "search_messages", map[string]any{"query": "invoice", "limit": 3}))

	cals := list(t, call(t, cs, "list_calendars", map[string]any{}))
	if len(cals) == 0 {
		t.Fatal("no calendars")
	}
	var calID string
	for _, c := range cals {
		if c.(map[string]any)["is_default_calendar"] == true {
			calID = c.(map[string]any)["id"].(string)
		}
	}
	if calID == "" {
		calID = cals[0].(map[string]any)["id"].(string)
	}
	now := time.Now().UTC()
	list(t, call(t, cs, "list_events", map[string]any{
		"calendar_id": calID, "start_datetime": now.Format(time.RFC3339), "end_datetime": now.Add(7 * 24 * time.Hour).Format(time.RFC3339), "limit": 10,
	}))

	chats := list(t, call(t, cs, "list_chats", map[string]any{"limit": 3}))
	if len(chats) > 0 {
		chatID := chats[0].(map[string]any)["id"].(string)
		list(t, call(t, cs, "list_chat_messages", map[string]any{"chat_id": chatID, "limit": 3}))
	}
}

func TestLiveDraftRoundTrip(t *testing.T) {
	cs := session(t)
	subject := fmt.Sprintf("msgraph-mcp live test %d", time.Now().Unix())
	draft := call(t, cs, "create_draft", map[string]any{
		"to": []any{"nobody@example.com"}, "subject": subject, "body": "Created and deleted by the msgraph-mcp live suite. Never sent.",
	})
	id, _ := draft["id"].(string)
	if id == "" || draft["is_draft"] != true {
		t.Fatal("create_draft: no id or not a draft")
	}
	deleted := false
	t.Cleanup(func() {
		if !deleted {
			_, _ = cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "delete_message", Arguments: map[string]any{"message_id": id}})
		}
	})
	got := call(t, cs, "get_message", map[string]any{"message_id": id})
	if got["subject"] != subject {
		t.Fatal("draft subject mismatch")
	}
	if call(t, cs, "delete_message", map[string]any{"message_id": id})["status"] != "deleted" {
		t.Fatal("delete_message")
	}
	deleted = true
}

// TestLiveSync runs a whole delta round on Drafts (a small folder), checks
// the deltaLink resumes, and checks ids are immutable-format and round-trip
// through get_message. It reads only and logs no message content.
func TestLiveSync(t *testing.T) {
	cs := session(t)

	var cursor any
	pages := 0
	for {
		page := call(t, cs, "delta_messages", map[string]any{"folder": "drafts", "cursor": cursor, "page_size": 10})
		for _, key := range []string{"messages", "removed", "cursor", "complete"} {
			if _, ok := page[key]; !ok {
				t.Fatalf("delta_messages: no %q key", key)
			}
		}
		cursor = page["cursor"]
		if pages++; page["complete"] == true {
			break
		}
		if pages > 50 {
			t.Fatal("drafts round did not complete in 50 pages")
		}
	}
	resumed := call(t, cs, "delta_messages", map[string]any{"cursor": cursor, "page_size": 10})
	if resumed["complete"] != true {
		t.Fatal("deltaLink did not return a complete page")
	}

	inbox := call(t, cs, "delta_messages", map[string]any{"folder": "inbox", "page_size": 1})
	msgs, _ := inbox["messages"].([]any)
	if len(msgs) == 0 {
		t.Fatal("inbox delta returned no messages")
	}
	m := msgs[0].(map[string]any)
	id, _ := m["id"].(string)
	// Immutable ids start with this prefix (Graph's documented example and
	// every id seen in testing); regular ids start "AAMk".
	if !strings.HasPrefix(id, "AAkALgAA") {
		t.Fatalf("id %.8s... is not an immutable id", id)
	}
	if got := call(t, cs, "get_message", map[string]any{"message_id": id}); got["id"] != id {
		t.Fatal("get_message returned a different id")
	}

	sent := list(t, call(t, cs, "list_messages", map[string]any{"folder_id": "sentitems", "limit": 1}))
	if len(sent) > 0 {
		conv, _ := sent[0].(map[string]any)["conversation_id"].(string)
		out := call(t, cs, "sent_in_conversation", map[string]any{"conversation_id": conv})
		items, _ := out["items"].([]any)
		if len(items) == 0 {
			t.Fatal("sent_in_conversation found nothing for a sent message's conversation")
		}
		for _, it := range items {
			if _, ok := it.(map[string]any)["body"]; !ok {
				t.Fatal("sent_in_conversation item has no body")
			}
		}
	}
}
