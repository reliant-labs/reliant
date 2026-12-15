// Copyright (c) 2025 Reliant Labs
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
)

// The tool speaks the streamable HTTP transport itself rather than through
// the MCP Go SDK's client because the SDK decodes a tool's inputSchema into a
// map, which loses the property order the snapshot keeps (it is the order a
// form lists params in). The exchange is three POSTs: initialize, the
// initialized notification, then tools/list until it has no nextCursor.

const (
	protocolVersion = "2025-06-18"
	// maxResponseBytes bounds one response; Google's Drive list is ~120 KB.
	maxResponseBytes = 32 << 20
	// maxPages bounds tools/list pagination.
	maxPages = 100
)

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      *int   `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcResponse struct {
	ID     *json.RawMessage `json:"id"`
	Result json.RawMessage  `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type session struct {
	hc     *http.Client
	url    string
	bearer string
	// id is the server's Mcp-Session-Id, when it keeps sessions.
	id     string
	nextID int
}

// fetchTools returns every tool a server's tools/list reports, each as the
// JSON object the server sent.
func fetchTools(ctx context.Context, hc *http.Client, url, bearer string) ([]json.RawMessage, error) {
	s := &session{hc: hc, url: url, bearer: bearer}
	if _, err := s.call(ctx, "initialize", map[string]any{
		"protocolVersion": protocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "reliant-mcpsnapshot", "version": "1"},
	}); err != nil {
		return nil, err
	}
	if err := s.notify(ctx, "notifications/initialized"); err != nil {
		return nil, err
	}
	var tools []json.RawMessage
	cursor := ""
	for page := 0; ; page++ {
		if page == maxPages {
			return nil, fmt.Errorf("tools/list: more than %d pages", maxPages)
		}
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := s.call(ctx, "tools/list", params)
		if err != nil {
			return nil, err
		}
		var res struct {
			Tools      []json.RawMessage `json:"tools"`
			NextCursor string            `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			return nil, fmt.Errorf("tools/list: %w", err)
		}
		tools = append(tools, res.Tools...)
		if res.NextCursor == "" {
			return tools, nil
		}
		cursor = res.NextCursor
	}
}

// call sends one request and returns its result.
func (s *session) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	s.nextID++
	id := s.nextID
	resp, err := s.post(ctx, rpcRequest{JSONRPC: "2.0", ID: &id, Method: method, Params: params})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", method, err)
	}
	defer resp.Body.Close()
	msg, err := readResponse(resp, id)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", method, err)
	}
	if msg.Error != nil {
		return nil, fmt.Errorf("%s: JSON-RPC error %d: %s", method, msg.Error.Code, msg.Error.Message)
	}
	if method == "initialize" {
		if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
			s.id = sid
		}
	}
	return msg.Result, nil
}

// notify sends one notification; the server answers 202 with no body.
func (s *session) notify(ctx context.Context, method string) error {
	resp, err := s.post(ctx, rpcRequest{JSONRPC: "2.0", Method: method})
	if err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
	resp.Body.Close()
	return nil
}

func (s *session) post(ctx context.Context, msg rpcRequest) (*http.Response, error) {
	body, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if msg.Method != "initialize" {
		req.Header.Set("MCP-Protocol-Version", protocolVersion)
	}
	if s.id != "" {
		req.Header.Set("Mcp-Session-Id", s.id)
	}
	if s.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+s.bearer)
	}
	resp, err := s.hc.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		err := fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
		if resp.StatusCode == http.StatusUnauthorized {
			if s.bearer == "" {
				return nil, fmt.Errorf("%w (the server needs a token: set %s)", err, bearerEnv)
			}
			return nil, fmt.Errorf("%w (the server refused %s)", err, bearerEnv)
		}
		return nil, err
	}
	return resp, nil
}

// readResponse returns the response to request id, from a JSON body or an
// SSE stream (which may carry the server's own requests and notifications
// first).
func readResponse(resp *http.Response, id int) (*rpcResponse, error) {
	body := io.LimitReader(resp.Body, maxResponseBytes)
	ct, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if ct != "text/event-stream" {
		data, err := io.ReadAll(body)
		if err != nil {
			return nil, err
		}
		return matchResponse(data, id)
	}
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 0, 64<<10), maxResponseBytes)
	var data bytes.Buffer
	for {
		more := sc.Scan()
		line := sc.Text()
		if !more || line == "" {
			if data.Len() > 0 {
				msg, err := matchResponse(data.Bytes(), id)
				if err == nil {
					return msg, nil
				}
				if !errors.Is(err, errNotOurs) {
					return nil, err
				}
				data.Reset()
			}
			if !more {
				if err := sc.Err(); err != nil {
					return nil, err
				}
				return nil, errors.New("the event stream ended without a response")
			}
			continue
		}
		if v, ok := strings.CutPrefix(line, "data:"); ok {
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(strings.TrimPrefix(v, " "))
		}
	}
}

var errNotOurs = errors.New("not the response to this request")

func matchResponse(data []byte, id int) (*rpcResponse, error) {
	var msg rpcResponse
	if err := json.Unmarshal(data, &msg); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	if msg.ID == nil || strings.TrimSpace(string(*msg.ID)) != fmt.Sprint(id) {
		return nil, errNotOurs
	}
	return &msg, nil
}
