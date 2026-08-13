package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"cairnfield/backend/search"
	"cairnfield/backend/store"
)

type mcpRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int             `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
}

func mcpRPC(t *testing.T, srv *Server, token, method string, params any) mcpRPCResponse {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  method,
		"params":  params,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res := httptest.NewRecorder()
	srv.Handler().ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("mcp %s status = %d body=%s", method, res.Code, res.Body.String())
	}
	var rpc mcpRPCResponse
	if err := json.Unmarshal(res.Body.Bytes(), &rpc); err != nil {
		t.Fatalf("mcp %s response = %s: %v", method, res.Body.String(), err)
	}
	if len(rpc.Error) > 0 {
		t.Fatalf("mcp %s error = %s", method, rpc.Error)
	}
	return rpc
}

type mcpCallResult struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	IsError bool `json:"isError"`
}

func mcpCallTool(t *testing.T, srv *Server, token, tool string, args map[string]any) mcpCallResult {
	t.Helper()
	rpc := mcpRPC(t, srv, token, "tools/call", map[string]any{"name": tool, "arguments": args})
	var result mcpCallResult
	if err := json.Unmarshal(rpc.Result, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestMCPInitializeAndListTools(t *testing.T) {
	db := testStore(t)
	defer db.Close()
	user := testUser(t, db)
	raw := createTestAPIToken(t, db, user.ID)
	srv := New(Options{Store: db})

	init := mcpRPC(t, srv, raw, "initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "test", "version": "0"},
	})
	var initResult struct {
		ServerInfo struct {
			Name string `json:"name"`
		} `json:"serverInfo"`
	}
	if err := json.Unmarshal(init.Result, &initResult); err != nil {
		t.Fatal(err)
	}
	if initResult.ServerInfo.Name != "cairnfield" {
		t.Fatalf("serverInfo.name = %q", initResult.ServerInfo.Name)
	}

	list := mcpRPC(t, srv, raw, "tools/list", map[string]any{})
	var tools struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(list.Result, &tools); err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range tools.Tools {
		names[tool.Name] = true
	}
	for _, want := range []string{"search_notes", "list_notes", "list_folders", "get_note", "create_note", "update_note"} {
		if !names[want] {
			t.Fatalf("tools/list missing %q (got %v)", want, names)
		}
	}
}

func TestMCPNoteRoundTrip(t *testing.T) {
	db := testStore(t)
	defer db.Close()
	user := testUser(t, db)
	raw := createTestAPIToken(t, db, user.ID)
	searchService, err := search.OpenPerUser(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer searchService.Close()
	srv := New(Options{Store: db, Search: searchService})

	created := mcpCallTool(t, srv, raw, "create_note", map[string]any{
		"title":       "MCP Round Trip",
		"folder_path": "/mcp",
		"content":     "hello from mcp",
	})
	if created.IsError {
		t.Fatalf("create_note: %s", created.Content[0].Text)
	}
	var createOut struct {
		Note     store.Note `json:"note"`
		Conflict bool       `json:"conflict"`
	}
	if err := json.Unmarshal([]byte(created.Content[0].Text), &createOut); err != nil {
		t.Fatal(err)
	}
	if createOut.Conflict || createOut.Note.Title != "MCP Round Trip" || createOut.Note.FolderPath != "/mcp" {
		t.Fatalf("create_note result = %s", created.Content[0].Text)
	}

	got := mcpCallTool(t, srv, raw, "get_note", map[string]any{"key": createOut.Note.Slug})
	if got.IsError {
		t.Fatalf("get_note: %s", got.Content[0].Text)
	}
	if !strings.Contains(got.Content[0].Text, "hello from mcp") {
		t.Fatalf("get_note content = %s", got.Content[0].Text)
	}

	updated := mcpCallTool(t, srv, raw, "update_note", map[string]any{
		"key":     createOut.Note.Slug,
		"content": "updated searchable needle",
	})
	if updated.IsError {
		t.Fatalf("update_note: %s", updated.Content[0].Text)
	}
	if !strings.Contains(updated.Content[0].Text, `"conflict":false`) {
		t.Fatalf("update_note result = %s", updated.Content[0].Text)
	}

	listed := mcpCallTool(t, srv, raw, "list_notes", map[string]any{"folder": "/mcp"})
	if listed.IsError || !strings.Contains(listed.Content[0].Text, "MCP Round Trip") {
		t.Fatalf("list_notes = %s", listed.Content[0].Text)
	}

	found := mcpCallTool(t, srv, raw, "search_notes", map[string]any{"query": "needle"})
	if found.IsError || !strings.Contains(found.Content[0].Text, "MCP Round Trip") {
		t.Fatalf("search_notes = %s", found.Content[0].Text)
	}
}

func TestMCPRequiresAuth(t *testing.T) {
	db := testStore(t)
	defer db.Close()
	user := testUser(t, db)
	raw := createTestAPIToken(t, db, user.ID)
	srv := New(Options{Store: db})

	body := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
	req := httptest.NewRequest(http.MethodPost, "/mcp", body)
	res := httptest.NewRecorder()
	srv.Handler().ServeHTTP(res, req)
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("no token: status = %d body=%s", res.Code, res.Body.String())
	}

	tokens, err := db.ListAPITokens(t.Context(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.RevokeAPIToken(t.Context(), user.ID, tokens[0].ID); err != nil {
		t.Fatal(err)
	}
	body = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
	req = httptest.NewRequest(http.MethodPost, "/mcp", body)
	req.Header.Set("Authorization", "Bearer "+raw)
	res = httptest.NewRecorder()
	srv.Handler().ServeHTTP(res, req)
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token: status = %d body=%s", res.Code, res.Body.String())
	}
}

func TestBearerTokenAuthenticatesWholeAPI(t *testing.T) {
	db := testStore(t)
	defer db.Close()
	user := testUser(t, db)
	raw := createTestAPIToken(t, db, user.ID)
	srv := New(Options{Store: db})

	// GET with a bearer token works without a session cookie.
	req := httptest.NewRequest(http.MethodGet, "/api/notes", nil)
	req.Header.Set("Authorization", "Bearer "+raw)
	res := httptest.NewRecorder()
	srv.Handler().ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("GET /api/notes: status = %d body=%s", res.Code, res.Body.String())
	}

	// Non-GET with a bearer token is CSRF-exempt.
	req = httptest.NewRequest(http.MethodPost, "/api/notes", strings.NewReader(`{"selected_folder":"/bearer"}`))
	req.Header.Set("Authorization", "Bearer "+raw)
	req.Header.Set("Content-Type", "application/json")
	res = httptest.NewRecorder()
	srv.Handler().ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("POST /api/notes (bearer): status = %d body=%s", res.Code, res.Body.String())
	}

	// Session-cookie requests still require the CSRF header.
	session := wsSessionToken(t, db, user.ID)
	req = httptest.NewRequest(http.MethodPost, "/api/notes", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: session})
	res = httptest.NewRecorder()
	srv.Handler().ServeHTTP(res, req)
	if res.Code != http.StatusForbidden {
		t.Fatalf("POST /api/notes (cookie, no CSRF): status = %d body=%s", res.Code, res.Body.String())
	}
}
