package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

type Client struct {
	Base  string
	Token string
	HTTP  *http.Client
}

func newClient(e Env, timeout time.Duration) *Client {
	return &Client{Base: e.BaseURL, Token: e.Token, HTTP: &http.Client{Timeout: timeout}}
}

func (c *Client) do(ctx context.Context, method, path string, body []byte) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	return b, resp.StatusCode, err
}

// GetJSON fetches a JSON endpoint such as /health.
func (c *Client) GetJSON(ctx context.Context, path string, out any) error {
	b, code, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("GET %s: HTTP %d", path, code)
	}
	return json.Unmarshal(b, out)
}

// Ping reports whether path answers 200.
func (c *Client) Ping(ctx context.Context, path string) error {
	_, code, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("HTTP %d", code)
	}
	return nil
}

type rpcResp struct {
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// RPC performs one stateless JSON-RPC call against /mcp.
func (c *Client) RPC(ctx context.Context, method string, params any) (json.RawMessage, error) {
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	b, code, err := c.do(ctx, http.MethodPost, "/mcp", body)
	if err != nil {
		return nil, err
	}
	if code == http.StatusUnauthorized || code == http.StatusForbidden {
		return nil, fmt.Errorf("HTTP %d: token missing or wrong (set CYCOM_TOKEN or --token)", code)
	}
	if code != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d: %s", code, bytes.TrimSpace(b))
	}
	var r rpcResp
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("bad response: %w", err)
	}
	if r.Error != nil {
		return nil, fmt.Errorf("rpc error %d: %s", r.Error.Code, r.Error.Message)
	}
	return r.Result, nil
}

type toolInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

func (c *Client) ListTools(ctx context.Context) ([]toolInfo, error) {
	raw, err := c.RPC(ctx, "tools/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var out struct {
		Tools []toolInfo `json:"tools"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out.Tools, nil
}

func (c *Client) CallTool(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	return c.RPC(ctx, "tools/call", map[string]any{"name": name, "arguments": args})
}
