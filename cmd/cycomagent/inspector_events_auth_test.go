package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Cytech-Team/CyComAgent-MCP/internal/runtime"
)

func TestInspectorEventsRequiresToken(t *testing.T) {
	dir := t.TempDir()
	rt, err := runtime.New(runtime.Config{Version: "test", StateDir: dir, PluginDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	h := inspectorEventsHandler(rt, "secret")
	for _, tc := range []struct {
		header, value string
		want          int
	}{
		{"", "", http.StatusUnauthorized},
		{"X-CyCom-Token", "wrong!", http.StatusUnauthorized},
		{"X-CyCom-Token", "secret", http.StatusOK},
		{"Authorization", "Bearer secret", http.StatusOK},
	} {
		req := httptest.NewRequest(http.MethodGet, "/inspector/events", nil)
		if tc.header != "" {
			req.Header.Set(tc.header, tc.value)
		}
		rr := httptest.NewRecorder()
		h(rr, req)
		if rr.Code != tc.want {
			t.Fatalf("%s=%q: got %d want %d", tc.header, tc.value, rr.Code, tc.want)
		}
	}
}
