// Package oauth is a single-owner OAuth 2.1 authorization server for MCP. The
// owner proves presence by typing a one-time passcode shown only on the machine.
package oauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	passcodeTTL = 2 * time.Minute
	requestTTL  = 10 * time.Minute
	codeTTL     = time.Minute
	accessTTL   = time.Hour
	refreshTTL  = 30 * 24 * time.Hour
	maxAttempts = 5
	maxSends    = 3 // passcodes per sendWindow, across all requests
	sendWindow  = 10 * time.Minute
	maxPending  = 50
	maxClients  = 100
	scope       = "mcp"
	pendingFile = "pending.txt"
)

type Config struct {
	PublicURL  string // https origin the tunnel serves, without a path
	StateDir   string
	ExtraHosts []string
	Notify     func(title, body string) error
}

type pending struct {
	clientID, clientName, redirect, state, challenge string
	passcode                                         string
	sentAt, created                                  time.Time
	attempts                                         int
}

type authCode struct {
	clientID, redirect, challenge string
	expires                       time.Time
}

type Server struct {
	public, dir string
	hosts       []string
	notify      func(string, string) error
	fetch       func(context.Context, string) (client, error)
	now         func() time.Time

	mu       sync.Mutex
	state    diskState
	requests map[string]*pending
	codes    map[string]authCode
	sends    []time.Time
}

func New(cfg Config) (*Server, error) {
	u, err := url.Parse(strings.TrimRight(cfg.PublicURL, "/"))
	if err != nil || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil ||
		!(u.Scheme == "https" || (u.Scheme == "http" && isLoopbackHost(u.Hostname()))) {
		return nil, errors.New("public URL must be an https origin, for example https://mcp.example.com")
	}
	dir := filepath.Join(cfg.StateDir, "oauth")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	st, err := loadState(dir)
	if err != nil {
		return nil, fmt.Errorf("load OAuth state: %w", err)
	}
	_ = os.Remove(filepath.Join(dir, pendingFile))
	return &Server{
		public: u.String(), dir: dir, hosts: append(append([]string{}, DefaultHosts...), cfg.ExtraHosts...),
		notify: cfg.Notify, fetch: fetchMetadata, now: time.Now,
		state: st, requests: map[string]*pending{}, codes: map[string]authCode{},
	}, nil
}

func (s *Server) Resource() string { return s.public + "/mcp" }

// Challenge is the WWW-Authenticate value that starts discovery.
func (s *Server) Challenge() string {
	return `Bearer resource_metadata="` + s.public + `/.well-known/oauth-protected-resource/mcp", scope="` + scope + `"`
}

// Paths are the routes that must be reachable through the tunnel.
func Paths() []string {
	return []string{
		"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp",
		"/.well-known/oauth-authorization-server", "/register", "/authorize", "/token",
	}
}

func (s *Server) Register(mux *http.ServeMux) {
	for i, p := range Paths() {
		h := []http.HandlerFunc{s.resourceMetadata, s.resourceMetadata, s.serverMetadata, s.register, s.authorize, s.token}[i]
		mux.HandleFunc(p, h)
	}
}

// Valid reports whether the request carries a live access token.
func (s *Server) Valid(r *http.Request) bool {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || tok == "" {
		return false
	}
	revoked := revokedBefore(s.dir)
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.state.Grants[hashToken(strings.TrimSpace(tok))]
	return ok && !g.Refresh && s.now().Before(g.Expires) && g.Issued.After(revoked)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func oauthError(w http.ResponseWriter, status int, code, desc string) {
	writeJSON(w, status, map[string]string{"error": code, "error_description": desc})
}

func (s *Server) resourceMetadata(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{
		"resource": s.Resource(), "authorization_servers": []string{s.public},
		"scopes_supported": []string{scope}, "bearer_methods_supported": []string{"header"},
	})
}

func (s *Server) serverMetadata(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{
		"issuer": s.public, "authorization_endpoint": s.public + "/authorize",
		"token_endpoint": s.public + "/token", "registration_endpoint": s.public + "/register",
		"response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none"},
		"scopes_supported": []string{scope}, "client_id_metadata_document_supported": true,
		"authorization_response_iss_parameter_supported": true,
	})
}

// register is Dynamic Client Registration, kept for clients without CIMD.
func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		ClientName   string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil || len(in.RedirectURIs) == 0 || len(in.RedirectURIs) > 10 {
		oauthError(w, 400, "invalid_client_metadata", "redirect_uris is required")
		return
	}
	for _, uri := range in.RedirectURIs {
		if !s.redirectAllowed(uri) {
			oauthError(w, 400, "invalid_redirect_uri", "redirect host is not allowed")
			return
		}
	}
	id := randomToken()
	c := client{Name: cleanName(in.ClientName), RedirectURIs: in.RedirectURIs, Created: s.now()}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.state.Clients) >= maxClients && !s.evictClientLocked() {
		oauthError(w, 429, "temporarily_unavailable", "client limit reached")
		return
	}
	s.state.Clients[id] = c
	if err := s.saveLocked(); err != nil {
		oauthError(w, 500, "server_error", "could not store client")
		return
	}
	writeJSON(w, 201, map[string]any{
		"client_id": id, "client_name": c.Name, "redirect_uris": c.RedirectURIs,
		"token_endpoint_auth_method": "none", "grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"},
	})
}

// evictClientLocked drops the oldest client that holds no token.
func (s *Server) evictClientLocked() bool {
	used := map[string]bool{}
	for _, g := range s.state.Grants {
		if s.now().Before(g.Expires) {
			used[g.ClientID] = true
		}
	}
	oldest := ""
	for id, c := range s.state.Clients {
		if !used[id] && (oldest == "" || c.Created.Before(s.state.Clients[oldest].Created)) {
			oldest = id
		}
	}
	delete(s.state.Clients, oldest)
	return oldest != ""
}

func (s *Server) saveLocked() error {
	for k, g := range s.state.Grants {
		if !s.now().Before(g.Expires) {
			delete(s.state.Grants, k)
		}
	}
	data, err := json.Marshal(s.state)
	if err != nil {
		return err
	}
	return writePrivate(filepath.Join(s.dir, "state.json"), data)
}

var page = template.Must(template.New("authorize").Parse(`<!doctype html><html lang="en"><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>Connect to CyComAgent</title>
<style>body{font:16px system-ui,sans-serif;max-width:26rem;margin:3rem auto;padding:0 1rem}input,button{font:inherit;padding:.6rem;width:100%;box-sizing:border-box;margin:.4rem 0}</style>
<h1>Connect to CyComAgent</h1>
{{if .Fatal}}<p>{{.Fatal}}</p>{{else}}
<p><b>{{.Client}}</b> is asking to control this computer. It will return to <b>{{.Host}}</b>.</p>
<p>ผู้ขอจะสั่งงานเครื่องนี้ได้ ถ้าคุณไม่ได้เป็นคนเริ่ม ให้ปิดหน้านี้</p>
{{if .Error}}<p role="alert">{{.Error}}</p>{{end}}
<form method="post" action="/authorize"><input type="hidden" name="request" value="{{.Request}}">
{{if .Sent}}<label>One-time passcode (shown on your computer)<input name="passcode" inputmode="numeric" autocomplete="one-time-code" maxlength="6" required autofocus></label>
<button name="action" value="verify">Connect</button>
{{else}}<button name="action" value="send">Send passcode to my computer</button>{{end}}
</form>{{end}}</html>`))

type view struct {
	Fatal, Client, Host, Request, Error string
	Sent                                bool
}

func render(w http.ResponseWriter, status int, v view) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
	w.WriteHeader(status)
	_ = page.Execute(w, v)
}

func viewFor(id string, p *pending) view {
	u, _ := url.Parse(p.redirect)
	return view{Client: p.clientName, Host: u.Host, Request: id, Sent: p.passcode != ""}
}

func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.begin(w, r)
	case http.MethodPost:
		s.submit(w, r)
	default:
		w.Header().Set("Allow", "GET, POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// begin validates the request. It sends nothing, so link previews and
// prefetchers cannot trigger notifications.
func (s *Server) begin(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id := q.Get("client_id")
	c, err := s.lookupClient(r.Context(), id)
	redirect := q.Get("redirect_uri")
	ok := false
	for _, reg := range c.RedirectURIs {
		ok = ok || redirectMatches(reg, redirect)
	}
	// Never redirect to an unverified URI.
	if err != nil || !ok || !s.redirectAllowed(redirect) {
		render(w, 400, view{Fatal: "Unknown client or redirect address."})
		return
	}
	if q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" || len(q.Get("code_challenge")) != 43 ||
		(q.Get("resource") != "" && q.Get("resource") != s.Resource()) || len(q.Get("state")) > 2048 {
		render(w, 400, view{Fatal: "Invalid authorization request."})
		return
	}
	p := &pending{clientID: id, clientName: c.Name, redirect: redirect, state: q.Get("state"), challenge: q.Get("code_challenge"), created: s.now()}
	key := randomToken()
	s.mu.Lock()
	s.pruneLocked()
	if len(s.requests) >= maxPending {
		// Drop the oldest so that a flood cannot lock the owner out.
		oldest := ""
		for k, v := range s.requests {
			if oldest == "" || v.created.Before(s.requests[oldest].created) {
				oldest = k
			}
		}
		delete(s.requests, oldest)
	}
	s.requests[key] = p
	v := viewFor(key, p)
	s.mu.Unlock()
	render(w, 200, v)
}

func (s *Server) pruneLocked() {
	now := s.now()
	for k, p := range s.requests {
		if now.Sub(p.created) > requestTTL {
			delete(s.requests, k)
		}
	}
	for k, c := range s.codes {
		if !now.Before(c.expires) {
			delete(s.codes, k)
		}
	}
	keep := s.sends[:0]
	for _, t := range s.sends {
		if now.Sub(t) < sendWindow {
			keep = append(keep, t)
		}
	}
	s.sends = keep
}

func (s *Server) submit(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if err := r.ParseForm(); err != nil {
		render(w, 400, view{Fatal: "Invalid form."})
		return
	}
	key := r.PostForm.Get("request")
	s.mu.Lock()
	s.pruneLocked()
	p, ok := s.requests[key]
	if !ok {
		s.mu.Unlock()
		render(w, 400, view{Fatal: "This request expired. Start again from your client."})
		return
	}
	switch r.PostForm.Get("action") {
	case "send":
		if p.passcode != "" || len(s.sends) >= maxSends {
			v := viewFor(key, p)
			s.mu.Unlock()
			if !v.Sent {
				v.Error = "Too many passcodes requested. Wait a few minutes."
			}
			render(w, 429, v)
			return
		}
		n, err := rand.Int(rand.Reader, big.NewInt(1000000))
		if err != nil {
			s.mu.Unlock()
			render(w, 500, view{Fatal: "Could not create a passcode."})
			return
		}
		p.passcode, p.sentAt = fmt.Sprintf("%06d", n.Int64()), s.now()
		s.sends = append(s.sends, p.sentAt)
		v := viewFor(key, p)
		msg := fmt.Sprintf("Passcode %s for %s (%s). Ignore this if you did not start it.", p.passcode, p.clientName, v.Host)
		// The 0600 file serves headless machines; the passcode is never logged.
		werr := writePrivate(filepath.Join(s.dir, pendingFile), []byte(p.sentAt.Add(passcodeTTL).Format(time.RFC3339)+"\n"+msg+"\n"))
		s.mu.Unlock()
		nerr := errors.New("no notifier")
		if s.notify != nil {
			nerr = s.notify("CyComAgent pairing", msg)
		}
		if nerr != nil {
			log.Printf("oauth: notification failed (%v); run: cycomagent --oauth-passcode", nerr)
			v.Error = "No notification could be shown. On the computer, run: cycomagent --oauth-passcode"
		}
		if werr != nil && nerr != nil {
			v.Error = "The passcode could not be delivered."
		}
		render(w, 200, v)
	case "verify":
		if p.passcode == "" || s.now().Sub(p.sentAt) > passcodeTTL {
			delete(s.requests, key)
			s.mu.Unlock()
			render(w, 400, view{Fatal: "The passcode expired. Start again from your client."})
			return
		}
		if subtle.ConstantTimeCompare([]byte(strings.TrimSpace(r.PostForm.Get("passcode"))), []byte(p.passcode)) != 1 {
			p.attempts++
			if p.attempts >= maxAttempts {
				delete(s.requests, key)
				s.mu.Unlock()
				render(w, 403, view{Fatal: "Too many wrong passcodes. Start again from your client."})
				return
			}
			v := viewFor(key, p)
			v.Error = "Wrong passcode."
			s.mu.Unlock()
			render(w, 403, v)
			return
		}
		delete(s.requests, key)
		_ = os.Remove(filepath.Join(s.dir, pendingFile))
		code := randomToken()
		s.codes[hashToken(code)] = authCode{clientID: p.clientID, redirect: p.redirect, challenge: p.challenge, expires: s.now().Add(codeTTL)}
		s.mu.Unlock()
		u, _ := url.Parse(p.redirect)
		q := u.Query()
		q.Set("code", code)
		q.Set("iss", s.public)
		if p.state != "" {
			q.Set("state", p.state)
		}
		u.RawQuery = q.Encode()
		log.Printf("oauth: paired %q returning to %s", p.clientName, u.Host)
		http.Redirect(w, r, u.String(), http.StatusSeeOther)
	default:
		s.mu.Unlock()
		render(w, 400, view{Fatal: "Invalid form."})
	}
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		oauthError(w, 400, "invalid_request", "invalid form")
		return
	}
	f := r.PostForm
	if res := f.Get("resource"); res != "" && res != s.Resource() {
		oauthError(w, 400, "invalid_target", "unknown resource")
		return
	}
	revoked := revokedBefore(s.dir)
	s.mu.Lock()
	defer s.mu.Unlock()
	switch f.Get("grant_type") {
	case "authorization_code":
		key := hashToken(f.Get("code"))
		c, ok := s.codes[key]
		delete(s.codes, key) // single use, even when the check below fails
		sum := sha256.Sum256([]byte(f.Get("code_verifier")))
		if !ok || !s.now().Before(c.expires) || c.clientID != f.Get("client_id") || c.redirect != f.Get("redirect_uri") ||
			len(f.Get("code_verifier")) < 43 || base64.RawURLEncoding.EncodeToString(sum[:]) != c.challenge {
			oauthError(w, 400, "invalid_grant", "invalid authorization code")
			return
		}
		s.issueLocked(w, c.clientID)
	case "refresh_token":
		key := hashToken(f.Get("refresh_token"))
		g, ok := s.state.Grants[key]
		if !ok || !g.Refresh || !s.now().Before(g.Expires) || !g.Issued.After(revoked) || g.ClientID != f.Get("client_id") {
			oauthError(w, 400, "invalid_grant", "invalid refresh token")
			return
		}
		delete(s.state.Grants, key) // rotation
		s.issueLocked(w, g.ClientID)
	default:
		oauthError(w, 400, "unsupported_grant_type", "unsupported grant type")
	}
}

func (s *Server) issueLocked(w http.ResponseWriter, clientID string) {
	access, refresh, now := randomToken(), randomToken(), s.now()
	s.state.Grants[hashToken(access)] = grant{ClientID: clientID, Issued: now, Expires: now.Add(accessTTL)}
	s.state.Grants[hashToken(refresh)] = grant{ClientID: clientID, Refresh: true, Issued: now, Expires: now.Add(refreshTTL)}
	if err := s.saveLocked(); err != nil {
		oauthError(w, 500, "server_error", "could not store token")
		return
	}
	writeJSON(w, 200, map[string]any{
		"access_token": access, "token_type": "Bearer", "expires_in": int(accessTTL.Seconds()),
		"refresh_token": refresh, "scope": scope,
	})
}

// PendingPasscode returns the live passcode message, for headless machines.
func PendingPasscode(stateDir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(stateDir, "oauth", pendingFile))
	if err != nil {
		return "", errors.New("no pending passcode")
	}
	expires, msg, _ := strings.Cut(string(data), "\n")
	t, err := time.Parse(time.RFC3339, expires)
	if err != nil || time.Now().After(t) {
		return "", errors.New("no pending passcode")
	}
	return strings.TrimSpace(msg), nil
}
