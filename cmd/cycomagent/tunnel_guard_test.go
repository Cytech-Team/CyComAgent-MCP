package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTunnelGuard(t *testing.T) {
	h := tunnelGuard(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	for _, tc := range []struct {
		host, path, cfIP string
		want             int
	}{
		{"127.0.0.1:7331", "/health", "", 200},
		{"[::1]:7331", "/", "", 200},
		{"localhost:7331", "/inspector/events", "", 200},
		{"mcp.example.com", "/mcp", "203.0.113.5", 200},
		{"mcp.example.com", "/authorize", "203.0.113.5", 200},
		{"mcp.example.com", "/health", "203.0.113.5", 404},
		{"mcp.example.com", "/inspector/events", "", 404},
		{"localhost", "/metrics", "203.0.113.5", 404},
	} {
		req := httptest.NewRequest(http.MethodGet, "http://x"+tc.path, nil)
		req.Host = tc.host
		if tc.cfIP != "" {
			req.Header.Set("Cf-Connecting-Ip", tc.cfIP)
		}
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != tc.want {
			t.Fatalf("%s %s: got %d want %d", tc.host, tc.path, rr.Code, tc.want)
		}
	}
}
