package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultHosts are the only remote hosts that may receive an authorization code
// or publish a client metadata document. Extend with Config.ExtraHosts.
var DefaultHosts = []string{"claude.ai", "claude.com", "chatgpt.com", "openai.com"}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) hostAllowed(host string) bool {
	for _, h := range s.hosts {
		if strings.EqualFold(h, host) {
			return true
		}
	}
	return false
}

// redirectAllowed blocks consent phishing: a stranger cannot register their own
// callback and then talk the owner into typing the passcode.
func (s *Server) redirectAllowed(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" || u.Host == "" {
		return false
	}
	switch u.Scheme {
	case "https":
		return s.hostAllowed(u.Hostname())
	case "http":
		return isLoopbackHost(u.Hostname())
	}
	return false
}

// redirectMatches is exact, except that loopback ports may differ (RFC 8252).
func redirectMatches(registered, got string) bool {
	if registered == got {
		return true
	}
	a, err1 := url.Parse(registered)
	b, err2 := url.Parse(got)
	return err1 == nil && err2 == nil && a.Scheme == "http" && b.Scheme == "http" &&
		isLoopbackHost(a.Hostname()) && a.Hostname() == b.Hostname() &&
		a.Path == b.Path && a.RawQuery == b.RawQuery
}

var metadataClient = &http.Client{
	Timeout:       5 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// lookupClient resolves a registered client ID, or a Client ID Metadata
// Document URL on an allowed host.
func (s *Server) lookupClient(ctx context.Context, id string) (client, error) {
	s.mu.Lock()
	c, ok := s.state.Clients[id]
	s.mu.Unlock()
	if ok {
		return c, nil
	}
	u, err := url.Parse(id)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.Path == "" || !s.hostAllowed(u.Hostname()) || (u.Port() != "" && u.Port() != "443") {
		return client{}, errors.New("unknown client")
	}
	return s.fetch(ctx, id)
}

func fetchMetadata(ctx context.Context, id string) (client, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, id, nil)
	if err != nil {
		return client{}, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := metadataClient.Do(req)
	if err != nil {
		return client{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return client{}, fmt.Errorf("client metadata: HTTP %d", res.StatusCode)
	}
	var doc struct {
		ClientID     string   `json:"client_id"`
		ClientName   string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&doc); err != nil {
		return client{}, err
	}
	if doc.ClientID != id || len(doc.RedirectURIs) == 0 {
		return client{}, errors.New("client metadata does not match its URL")
	}
	return client{Name: cleanName(doc.ClientName), RedirectURIs: doc.RedirectURIs}, nil
}

// cleanName keeps a self-declared name from forging notification text.
func cleanName(s string) string {
	out := make([]rune, 0, 40)
	for _, r := range s {
		if len(out) == 40 {
			break
		}
		if r >= ' ' && r != '<' && r != '>' && r != '&' && r != 0x7f && !(r >= 0x200b && r <= 0x206f) {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return "MCP client"
	}
	return string(out)
}
