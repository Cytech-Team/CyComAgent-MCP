package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

const (
	verifier = "0123456789012345678901234567890123456789012"
	redirect = "https://claude.ai/api/mcp/auth_callback"
)

type rig struct {
	t      *testing.T
	s      *Server
	mux    *http.ServeMux
	client string
	code   string
	clock  time.Time
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, clock: time.Now(), mux: http.NewServeMux()}
	s, err := New(Config{PublicURL: "https://mcp.example.com", StateDir: t.TempDir(), Notify: func(_, body string) error {
		r.code = regexp.MustCompile(`Passcode (\d{6})`).FindStringSubmatch(body)[1]
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return r.clock }
	s.Register(r.mux)
	r.s = s
	req := httptest.NewRequest("POST", "/register", strings.NewReader(`{"client_name":"Claude","redirect_uris":["`+redirect+`"]}`))
	rr := r.do(req)
	var out map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil || rr.Code != 201 {
		t.Fatalf("register: %d %s", rr.Code, rr.Body)
	}
	r.client = out["client_id"].(string)
	return r
}

func (r *rig) do(req *http.Request) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	r.mux.ServeHTTP(rr, req)
	return rr
}

func (r *rig) post(path string, v url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r.do(req)
}

func challenge() string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (r *rig) begin() string {
	r.t.Helper()
	q := url.Values{"client_id": {r.client}, "redirect_uri": {redirect}, "response_type": {"code"},
		"code_challenge": {challenge()}, "code_challenge_method": {"S256"}, "state": {"xyz"}}
	rr := r.do(httptest.NewRequest("GET", "/authorize?"+q.Encode(), nil))
	m := regexp.MustCompile(`name="request" value="([^"]+)"`).FindStringSubmatch(rr.Body.String())
	if m == nil {
		r.t.Fatalf("authorize: %d %s", rr.Code, rr.Body)
	}
	return m[1]
}

func (r *rig) send(id string) int {
	return r.post("/authorize", url.Values{"request": {id}, "action": {"send"}}).Code
}

func (r *rig) verify(id, pass string) *httptest.ResponseRecorder {
	return r.post("/authorize", url.Values{"request": {id}, "action": {"verify"}, "passcode": {pass}})
}

func (r *rig) wrong() string {
	if r.code == "000000" {
		return "000001"
	}
	return "000000"
}

func (r *rig) valid(token string) bool {
	req := httptest.NewRequest("POST", "/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	return r.s.Valid(req)
}

func TestPairingFlow(t *testing.T) {
	r := newRig(t)
	id := r.begin()
	if r.code != "" {
		t.Fatal("GET must not send a passcode")
	}
	if got := r.send(id); got != 200 {
		t.Fatalf("send: %d", got)
	}
	if msg, err := PendingPasscode(strings.TrimSuffix(r.s.dir, "/oauth")); err != nil || !strings.Contains(msg, r.code) {
		t.Fatalf("headless passcode: %q %v", msg, err)
	}
	rr := r.verify(id, r.code)
	loc, _ := url.Parse(rr.Header().Get("Location"))
	if rr.Code != 303 || loc.Host != "claude.ai" || loc.Query().Get("state") != "xyz" || loc.Query().Get("iss") != "https://mcp.example.com" {
		t.Fatalf("verify: %d %s", rr.Code, loc)
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {loc.Query().Get("code")}, "client_id": {r.client},
		"redirect_uri": {redirect}, "code_verifier": {verifier}, "resource": {r.s.Resource()}}
	tok := r.post("/token", form)
	var out struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
	}
	if err := json.Unmarshal(tok.Body.Bytes(), &out); err != nil || tok.Code != 200 {
		t.Fatalf("token: %d %s", tok.Code, tok.Body)
	}
	if !r.valid(out.Access) || r.valid(out.Refresh) {
		t.Fatal("only the access token may call MCP")
	}
	if r.post("/token", form).Code != 400 {
		t.Fatal("authorization code must be single use")
	}
	refresh := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {out.Refresh}, "client_id": {r.client}}
	if rr := r.post("/token", refresh); rr.Code != 200 {
		t.Fatalf("refresh: %s", rr.Body)
	}
	if r.post("/token", refresh).Code != 400 {
		t.Fatal("refresh token must rotate")
	}
	r.clock = r.clock.Add(accessTTL + time.Second)
	if r.valid(out.Access) {
		t.Fatal("access token must expire")
	}
	r.clock = r.clock.Add(-accessTTL - time.Second)
	if err := RevokeAll(r.s.dir); err != nil {
		t.Fatal(err)
	}
	if r.valid(out.Access) {
		t.Fatal("revoke-all must apply to a running server")
	}
}

func TestPasscodeLimits(t *testing.T) {
	r := newRig(t)
	id := r.begin()
	r.send(id)
	for i := 1; i < maxAttempts; i++ {
		if r.verify(id, r.wrong()).Code != 403 {
			t.Fatal("wrong passcode accepted")
		}
	}
	r.verify(id, r.wrong())
	if r.verify(id, r.code).Code != 400 {
		t.Fatal("request must die after too many attempts")
	}

	id = r.begin()
	r.send(id)
	r.clock = r.clock.Add(passcodeTTL + time.Second)
	if r.verify(id, r.code).Code != 400 {
		t.Fatal("expired passcode accepted")
	}

	r.send(r.begin())
	if r.send(r.begin()) != 429 {
		t.Fatal("passcode sends must be rate limited")
	}
}

func TestRejectsForeignRedirects(t *testing.T) {
	r := newRig(t)
	for _, uri := range []string{"https://evil.example/cb", "https://claude.ai.evil.example/cb", "http://claude.ai/cb", "https://u@claude.ai/cb"} {
		if r.s.redirectAllowed(uri) {
			t.Fatalf("allowed %s", uri)
		}
		rr := r.do(httptest.NewRequest("POST", "/register", strings.NewReader(`{"redirect_uris":["`+uri+`"]}`)))
		if rr.Code != 400 {
			t.Fatalf("registered %s", uri)
		}
	}
	if !redirectMatches("http://127.0.0.1:1/cb", "http://127.0.0.1:52111/cb") {
		t.Fatal("loopback port must be flexible")
	}
	if _, err := r.s.lookupClient(context.Background(), "https://evil.example/client.json"); err == nil {
		t.Fatal("fetched metadata from a foreign host")
	}
}
