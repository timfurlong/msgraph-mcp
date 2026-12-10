package tools

import (
	"context"
	"net/url"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/timfurlong/msgraph-mcp/internal/graph"
	"github.com/timfurlong/msgraph-mcp/internal/trim"
	"github.com/timfurlong/msgraph-mcp/internal/unsub"
)

// maxUnsubscribeIDs caps batch_unsubscribe_messages lower than the other
// batch tools: each message costs a Graph read plus a request to the
// sender, run a few at a time rather than in one $batch.
const maxUnsubscribeIDs = 100

// unsubscribeWorkers is how many messages batch_unsubscribe_messages works
// on at once.
const unsubscribeWorkers = 4

// oneClickClient sends RFC 8058 one-click requests. Tests replace it with a
// client that trusts their local TLS server.
var oneClickClient = unsub.NewClient()

type unsubscribeIn struct {
	MessageID string  `json:"message_id"`
	Mailbox   *string `json:"mailbox"`
	Method    string  `json:"method"`
}

type batchUnsubscribeIn struct {
	MessageIDs []string `json:"message_ids"`
	Mailbox    *string  `json:"mailbox"`
}

// betaURL is the Graph beta endpoint matching the client's v1.0 base URL.
// The message unsubscribe action exists only in beta.
func betaURL(g *graph.Client) string {
	return strings.TrimSuffix(g.BaseURL, "/v1.0") + "/beta"
}

// unsubscribeMessage unsubscribes from the mailing list a message came
// from. method "auto" (or "") sends the RFC 8058 one-click POST when the
// message offers it, falling back to Graph's mailto action if that fails;
// "one_click" and "mailto" use only that method.
func unsubscribeMessage(ctx context.Context, g *graph.Client, mailbox *string, id, method string) (M, error) {
	switch method {
	case "":
		method = "auto"
	case "auto", "one_click", "mailto":
	default:
		return nil, graph.Invalid("`method` must be auto, one_click or mailto (got %s)", pyRepr(method))
	}
	path := messagePath(mailbox, id)
	msg, err := g.Do(ctx, "GET", path, url.Values{"$select": {"subject,from,sender,internetMessageHeaders"}}, nil)
	if err != nil {
		return nil, err
	}
	headers, _ := msg["internetMessageHeaders"].([]any)
	info, ok := unsub.FromHeaders(headers)
	if !ok {
		return nil, graph.Invalid("message has no List-Unsubscribe header, so there is nothing to unsubscribe with here. Look for an unsubscribe link in its body (get_message with include_body=true).")
	}
	oneClick := info.OneClickURL()
	mailto := ""
	if len(info.Mailto) > 0 {
		mailto = info.Mailto[0]
	}
	out := M{"id": id, "subject": msg["subject"], "from": trim.Message(msg, false, false)["from"]}

	switch method {
	case "one_click":
		if oneClick == "" {
			return nil, graph.Invalid("message doesn't offer one-click unsubscribe (an https List-Unsubscribe entry plus List-Unsubscribe-Post: List-Unsubscribe=One-Click).%s", otherOptions(info))
		}
		return postOneClick(ctx, out, oneClick)
	case "mailto":
		if mailto == "" {
			return nil, graph.Invalid("message's List-Unsubscribe has no mailto: entry.%s", otherOptions(info))
		}
		return mailtoUnsubscribe(ctx, g, out, mailbox, id, mailto)
	}

	if oneClick != "" {
		res, err := postOneClick(ctx, out, oneClick)
		if err == nil || mailto == "" {
			return res, err
		}
		// RFC 2369: use another entry only when the first one failed.
		out["one_click_error"] = err.Error()
	}
	if mailto != "" {
		return mailtoUnsubscribe(ctx, g, out, mailbox, id, mailto)
	}
	return nil, graph.Invalid("message's List-Unsubscribe offers only web links without one-click support, which need a browser: %s", strings.Join(info.URLs, ", "))
}

// otherOptions names what else a message's List-Unsubscribe offers, for an
// error about the method that was asked for.
func otherOptions(info unsub.Info) string {
	switch {
	case info.OneClick:
		return " It does offer one-click: use method=one_click or auto."
	case len(info.Mailto) > 0:
		return " It does have a mailto: entry: use method=mailto or auto."
	case len(info.URLs) > 0:
		return " Its web links need a browser: " + strings.Join(info.URLs, ", ")
	}
	return ""
}

func postOneClick(ctx context.Context, out M, target string) (M, error) {
	status, err := unsub.Post(ctx, oneClickClient, target)
	if err != nil {
		return nil, err
	}
	out["method"] = "one_click"
	out["url"] = target
	out["status"] = status
	return out, nil
}

// mailtoUnsubscribe runs Graph's message unsubscribe action, which mails
// the first mailto: entry from the mailbox and moves the message to Deleted
// Items.
func mailtoUnsubscribe(ctx context.Context, g *graph.Client, out M, mailbox *string, id, mailto string) (M, error) {
	if _, err := g.Do(ctx, "POST", betaURL(g)+messagePath(mailbox, id)+"/unsubscribe", nil, nil); err != nil {
		return nil, err
	}
	out["method"] = "mailto"
	out["mailto"] = mailto
	out["moved_to"] = "deleteditems"
	return out, nil
}

func batchUnsubscribe(ctx context.Context, g *graph.Client, in batchUnsubscribeIn) (any, error) {
	if len(in.MessageIDs) == 0 {
		return nil, graph.Invalid("`message_ids` must be a non-empty list")
	}
	if len(in.MessageIDs) > maxUnsubscribeIDs {
		return nil, graph.Invalid("`message_ids` exceeds maximum of %d per call", maxUnsubscribeIDs)
	}
	results := make([]any, len(in.MessageIDs))
	ok := make([]bool, len(in.MessageIDs))
	sem := make(chan struct{}, unsubscribeWorkers)
	var wg sync.WaitGroup
	for i, id := range in.MessageIDs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			entry := M{"id": id}
			res, err := unsubscribeMessage(ctx, g, in.Mailbox, id, "auto")
			if err != nil {
				entry["ok"] = false
				entry["error"] = err.Error()
			} else {
				ok[i] = true
				entry["ok"] = true
				entry["method"] = res["method"]
				if e, has := res["one_click_error"]; has {
					entry["one_click_error"] = e
				}
			}
			results[i] = entry
		}()
	}
	wg.Wait()
	succeeded := 0
	for _, o := range ok {
		if o {
			succeeded++
		}
	}
	return M{"results": results, "summary": M{"total": len(results), "succeeded": succeeded, "failed": len(results) - succeeded}}, nil
}

func registerMailUnsubscribe(s *mcp.Server, g *graph.Client) {
	add(s, "unsubscribe_message", func(ctx context.Context, in unsubscribeIn) (any, error) {
		return unsubscribeMessage(ctx, g, in.Mailbox, in.MessageID, in.Method)
	})
	add(s, "batch_unsubscribe_messages", func(ctx context.Context, in batchUnsubscribeIn) (any, error) {
		return batchUnsubscribe(ctx, g, in)
	})
}
