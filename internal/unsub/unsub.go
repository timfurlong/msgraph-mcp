// Package unsub reads a message's mailing-list unsubscribe headers
// (List-Unsubscribe from RFC 2369, List-Unsubscribe-Post from RFC 8058) and
// sends RFC 8058 one-click unsubscribe requests.
package unsub

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// Body is the RFC 8058 one-click request body, which is also the value the
// List-Unsubscribe-Post header must carry.
const Body = "List-Unsubscribe=One-Click"

// Info is what a message's unsubscribe headers offer.
type Info struct {
	// Mailto holds the mailto: entries, in header order.
	Mailto []string
	// URLs holds the http and https entries, in header order.
	URLs []string
	// OneClick is true when List-Unsubscribe-Post asks for a one-click POST
	// and List-Unsubscribe has an https entry to send it to.
	OneClick bool
}

// FromHeaders reads Graph's internetMessageHeaders, a list of {name, value}
// objects. ok is false when the message has no List-Unsubscribe header with
// a mailto or web entry.
func FromHeaders(headers []any) (Info, bool) {
	var list, post string
	var haveList, havePost bool
	for _, h := range headers {
		m, _ := h.(map[string]any)
		name, _ := m["name"].(string)
		value, _ := m["value"].(string)
		switch {
		case !haveList && strings.EqualFold(name, "List-Unsubscribe"):
			list, haveList = value, true
		case !havePost && strings.EqualFold(name, "List-Unsubscribe-Post"):
			post, havePost = value, true
		}
	}
	var info Info
	for _, uri := range Parse(list) {
		switch scheme(uri) {
		case "mailto":
			info.Mailto = append(info.Mailto, uri)
		case "https", "http":
			info.URLs = append(info.URLs, uri)
		}
	}
	if len(info.Mailto) == 0 && len(info.URLs) == 0 {
		return Info{}, false
	}
	// Folding can put whitespace inside the value; the RFC's value has none.
	info.OneClick = strings.EqualFold(strings.Join(strings.Fields(post), ""), Body) && firstHTTPS(info.URLs) != ""
	return info, true
}

// OneClickURL is the https entry a one-click request goes to, or "" when the
// message doesn't offer one-click unsubscribe.
func (i Info) OneClickURL() string {
	if !i.OneClick {
		return ""
	}
	return firstHTTPS(i.URLs)
}

func firstHTTPS(urls []string) string {
	for _, u := range urls {
		if scheme(u) == "https" {
			return u
		}
	}
	return ""
}

// scheme is a URI's lowercased scheme, or "" when it has none.
func scheme(uri string) string {
	i := strings.IndexByte(uri, ':')
	if i <= 0 {
		return ""
	}
	return strings.ToLower(uri[:i])
}

// Parse returns the angle-bracketed URIs of a List-Unsubscribe value in
// order, following RFC 2369's parsing rules: whitespace and (comments)
// around entries are skipped, whitespace inside the brackets is dropped,
// and anything other than a comma after an entry ends the list.
func Parse(value string) []string {
	var out []string
	s := value
	for {
		s = skipSpaceAndComments(s)
		if !strings.HasPrefix(s, "<") {
			return out
		}
		end := strings.IndexByte(s, '>')
		if end < 0 {
			return out
		}
		if uri := strings.Join(strings.Fields(s[1:end]), ""); uri != "" {
			out = append(out, uri)
		}
		s = skipSpaceAndComments(s[end+1:])
		if !strings.HasPrefix(s, ",") {
			return out
		}
		s = s[1:]
	}
}

func skipSpaceAndComments(s string) string {
	for {
		s = strings.TrimLeft(s, " \t\r\n")
		if !strings.HasPrefix(s, "(") {
			return s
		}
		depth := 0
		i := 0
		for ; i < len(s); i++ {
			if s[i] == '(' {
				depth++
			} else if s[i] == ')' {
				depth--
			}
			if depth == 0 {
				break
			}
		}
		if i >= len(s) {
			return ""
		}
		s = s[i+1:]
	}
}

// NewClient returns the HTTP client one-click requests go out on. The URL
// comes from a message anyone could have sent, so the client connects only
// to public addresses. It keeps no cookies, and it doesn't follow redirects:
// RFC 8058 forbids senders from redirecting, since a redirected POST often
// turns into a GET.
func NewClient() *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: publicOnly}
	return &http.Client{
		Transport: &http.Transport{
			DialContext:         dialer.DialContext,
			TLSHandshakeTimeout: 10 * time.Second,
			ForceAttemptHTTP2:   true,
		},
		Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// sharedAddressSpace is 100.64.0.0/10 (RFC 6598, carrier-grade NAT and
// Tailscale), which netip doesn't count as private.
var sharedAddressSpace = netip.MustParsePrefix("100.64.0.0/10")

// publicOnly refuses a connection to any address that isn't public.
func publicOnly(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || sharedAddressSpace.Contains(ip) {
		return fmt.Errorf("refusing to connect to non-public address %s", ip)
	}
	return nil
}

// Post sends an RFC 8058 one-click request to rawURL and returns the HTTP
// status. A failure to connect, or a status outside 2xx, is an error.
func Post(ctx context.Context, c *http.Client, rawURL string) (int, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return 0, fmt.Errorf("one-click unsubscribe needs an https URL (got %q)", rawURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, strings.NewReader(Body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "msgraph-mcp")
	resp, err := c.Do(req)
	if err != nil {
		// url.Error repeats the whole URL; the host is enough.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return 0, fmt.Errorf("one-click unsubscribe POST to %s failed: %v", u.Host, err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return resp.StatusCode, fmt.Errorf("one-click unsubscribe POST to %s returned HTTP %d", u.Host, resp.StatusCode)
	}
	return resp.StatusCode, nil
}
