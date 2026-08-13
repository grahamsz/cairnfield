// File overview: MCP (Model Context Protocol) endpoint at /mcp.
// Authenticates with the same cairnfield_... API tokens as the clipper API
// (Authorization: Bearer ...) and exposes note search/read/write tools that
// delegate to the existing REST handlers, so versioning, conflicts, search
// indexing and websocket broadcasts behave exactly as in the web app.

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"

	"cairnfield/backend/store"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// handleMCP serves the streamable-HTTP MCP endpoint. Auth is resolved by
// withCurrentUser: an API token (bearer) or a session cookie.
func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	cu := current(r)
	if cu.User.ID == 0 {
		writeAPIError(w, http.StatusUnauthorized, "login required")
		return
	}
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return s.mcpServer(cu)
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	handler.ServeHTTP(w, r)
}

func (s *Server) mcpServer(cu currentUser) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "cairnfield", Version: "dev"}, nil)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "search_notes",
		Description: "Full-text search over the user's own notes. Supports operators: title:, path:, tag:, after:YYYY-MM-DD, before:YYYY-MM-DD, year:YYYY, is:encrypted, is:shared, has:image, quoted phrases. Encrypted notes are never indexed.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpSearchInput) (*mcp.CallToolResult, any, error) {
		q := url.Values{}
		q.Set("q", in.Query)
		if in.Page > 0 {
			q.Set("page", strconv.Itoa(in.Page))
		}
		return s.mcpAPI(ctx, cu, http.MethodGet, "/api/search?"+q.Encode(), nil)
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_notes",
		Description: "List note summaries (id, slug, title, folder, preview) for a folder, the trash, or starred notes. Paginated, 25 per page.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpListInput) (*mcp.CallToolResult, any, error) {
		q := url.Values{}
		if in.Folder != "" {
			q.Set("folder", in.Folder)
		}
		if in.Descendants {
			q.Set("descendants", "1")
		}
		if in.Starred {
			q.Set("starred", "1")
		}
		if in.Trash {
			q.Set("trash", "1")
		}
		if in.Page > 0 {
			q.Set("page", strconv.Itoa(in.Page))
		}
		path := "/api/notes"
		if len(q) > 0 {
			path += "?" + q.Encode()
		}
		return s.mcpAPI(ctx, cu, http.MethodGet, path, nil)
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_folders",
		Description: "List all of the user's folders.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		return s.mcpAPI(ctx, cu, http.MethodGet, "/api/folders", nil)
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_note",
		Description: "Get a note by numeric id or 8-letter slug: metadata, current version (markdown content), shares and assets. Encrypted notes return ciphertext.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpNoteKeyInput) (*mcp.CallToolResult, any, error) {
		return s.mcpAPI(ctx, cu, http.MethodGet, "/api/notes/"+url.PathEscape(in.Key), nil)
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "create_note",
		Description: "Create a note, optionally setting title, folder and markdown content.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpCreateInput) (*mcp.CallToolResult, any, error) {
		result, out, err := s.mcpAPI(ctx, cu, http.MethodPost, "/api/notes", map[string]any{"selected_folder": in.FolderPath})
		if err != nil || result.IsError || in.Title == "" && in.Content == "" {
			return result, out, err
		}
		var created struct {
			Note    store.Note        `json:"note"`
			Version store.NoteVersion `json:"version"`
		}
		if err := json.Unmarshal([]byte(mcpResultText(result)), &created); err != nil {
			return mcpError(fmt.Sprintf("parsing created note: %v", err)), nil, nil
		}
		title := in.Title
		if title == "" {
			title = created.Note.Title
		}
		folder := created.Note.FolderPath
		if in.FolderPath != "" {
			folder = in.FolderPath
		}
		return s.mcpAPI(ctx, cu, http.MethodPut, "/api/notes/"+strconv.FormatInt(created.Note.ID, 10), map[string]any{
			"title":           title,
			"folder_path":     folder,
			"content":         in.Content,
			"base_version_id": created.Version.ID,
		})
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "update_note",
		Description: "Save a note's title, folder and/or markdown content. Omitted fields keep their current values. Pass base_version_id from an earlier get_note to detect conflicts; the result contains conflict: true when someone else saved in between (the note is then kept as a conflicted version, not overwritten).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpUpdateInput) (*mcp.CallToolResult, any, error) {
		result, out, err := s.mcpAPI(ctx, cu, http.MethodGet, "/api/notes/"+url.PathEscape(in.Key), nil)
		if err != nil || result.IsError {
			return result, out, err
		}
		var current struct {
			Note    store.Note        `json:"note"`
			Version store.NoteVersion `json:"version"`
		}
		if err := json.Unmarshal([]byte(mcpResultText(result)), &current); err != nil {
			return mcpError(fmt.Sprintf("parsing note: %v", err)), nil, nil
		}
		title := in.Title
		if title == "" {
			title = current.Note.Title
		}
		folder := in.FolderPath
		if folder == "" {
			folder = current.Note.FolderPath
		}
		content := in.Content
		if content == "" {
			content = current.Version.Content
		}
		base := in.BaseVersionID
		if base == 0 {
			base = current.Version.ID
		}
		return s.mcpAPI(ctx, cu, http.MethodPut, "/api/notes/"+strconv.FormatInt(current.Note.ID, 10), map[string]any{
			"title":           title,
			"folder_path":     folder,
			"content":         content,
			"base_version_id": base,
		})
	})

	return server
}

type mcpSearchInput struct {
	Query string `json:"query" jsonschema:"search query (free text and/or operators like title:, path:, tag:)"`
	Page  int    `json:"page,omitempty" jsonschema:"1-based result page (25 per page)"`
}

type mcpListInput struct {
	Folder      string `json:"folder,omitempty" jsonschema:"folder path to list, e.g. /clips; omit for all folders"`
	Descendants bool   `json:"descendants,omitempty" jsonschema:"include notes in subfolders of folder"`
	Starred     bool   `json:"starred,omitempty" jsonschema:"list starred notes instead"`
	Trash       bool   `json:"trash,omitempty" jsonschema:"list trashed notes instead"`
	Page        int    `json:"page,omitempty" jsonschema:"1-based result page (25 per page)"`
}

type mcpNoteKeyInput struct {
	Key string `json:"key" jsonschema:"numeric note id or 8-letter slug"`
}

type mcpCreateInput struct {
	Title      string `json:"title,omitempty" jsonschema:"note title"`
	FolderPath string `json:"folder_path,omitempty" jsonschema:"folder path, e.g. /clips; omit for the default folder"`
	Content    string `json:"content,omitempty" jsonschema:"markdown body"`
}

type mcpUpdateInput struct {
	Key           string `json:"key" jsonschema:"numeric note id or 8-letter slug"`
	Title         string `json:"title,omitempty" jsonschema:"new title; omit to keep current"`
	FolderPath    string `json:"folder_path,omitempty" jsonschema:"new folder path; omit to keep current"`
	Content       string `json:"content,omitempty" jsonschema:"new markdown body; omit to keep current"`
	BaseVersionID int64  `json:"base_version_id,omitempty" jsonschema:"version id from an earlier get_note, for conflict detection; omit to use the current version"`
}

// mcpAPI dispatches an internal request through the REST API as cu and wraps
// the JSON response (or error status) in an MCP tool result.
func (s *Server) mcpAPI(ctx context.Context, cu currentUser, method, path string, body any) (*mcp.CallToolResult, any, error) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, nil, err
		}
		reader = bytes.NewReader(data)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req = req.WithContext(context.WithValue(ctx, currentUserKey, cu))
	rec := httptest.NewRecorder()
	s.handleAPI(rec, req)
	if rec.Code >= 400 {
		return mcpError(fmt.Sprintf("API error %d: %s", rec.Code, rec.Body.String())), nil, nil
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: rec.Body.String()}}}, nil, nil
}

func mcpError(message string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: message}}}
}

func mcpResultText(result *mcp.CallToolResult) string {
	if result == nil || len(result.Content) == 0 {
		return ""
	}
	if text, ok := result.Content[0].(*mcp.TextContent); ok {
		return text.Text
	}
	return ""
}
