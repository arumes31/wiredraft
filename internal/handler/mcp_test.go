package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"wiredraft/internal/auth"
)

type mcpAnswer struct {
	Result struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError         bool   `json:"isError"`
		ProtocolVersion string `json:"protocolVersion"`
	} `json:"result"`
	Error *mcpError `json:"error"`
}

func mcpPost(t *testing.T, handler http.Handler, token, method string, params any) (*httptest.ResponseRecorder, mcpAnswer) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp", bytes.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	var answer mcpAnswer
	if response.Code == http.StatusOK {
		if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
			t.Fatalf("decoding %s answer %q: %v", method, response.Body.String(), err)
		}
	}
	return response, answer
}

// callTool returns the tool's text content decoded as JSON.
func callTool(t *testing.T, handler http.Handler, token, name string, arguments map[string]any, wantError bool) map[string]any {
	t.Helper()
	_, answer := mcpPost(t, handler, token, "tools/call", map[string]any{"name": name, "arguments": arguments})
	if answer.Error != nil || len(answer.Result.Content) != 1 {
		t.Fatalf("%s answer = %+v", name, answer)
	}
	if answer.Result.IsError != wantError {
		t.Fatalf("%s isError = %v, want %v: %s", name, answer.Result.IsError, wantError, answer.Result.Content[0].Text)
	}
	var decoded map[string]any
	_ = json.Unmarshal([]byte(answer.Result.Content[0].Text), &decoded)
	return decoded
}

func TestMCPDrawsAndReadsAPlanWithAnAPIToken(t *testing.T) {
	handler, authManager, topologyStore := newAuthenticatedTestHandler(t, auth.Config{
		AdminUsername: "admin", AdminPassword: authTestPassword,
	})
	vienna := createTestOrganization(t, topologyStore, "Vienna")
	berlin := createTestOrganization(t, topologyStore, "Berlin")
	for _, organization := range testOrganizationRefs(t, topologyStore) {
		if err := authManager.RegisterOrganization(organization); err != nil {
			t.Fatal(err)
		}
	}
	user, err := authManager.CreateUser(t.Context(), "planner", authTestPassword, auth.Access{
		Role: auth.RoleUser, OrganizationIDs: []string{vienna.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := authManager.CreateAPIToken(t.Context(), user.ID, "claude")
	if err != nil {
		t.Fatal(err)
	}

	if response, _ := mcpPost(t, handler, "wd_wrong", "tools/list", nil); response.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d, want 401", response.Code)
	}
	if _, answer := mcpPost(t, handler, token, "initialize", map[string]any{"protocolVersion": "2025-06-18"}); answer.Result.ProtocolVersion != "2025-06-18" {
		t.Fatalf("initialize answer = %+v", answer)
	}
	_, list := mcpPost(t, handler, token, "tools/list", nil)
	if len(list.Result.Tools) != len(mcpTools) {
		t.Fatalf("listed %d tools, want %d", len(list.Result.Tools), len(mcpTools))
	}
	for _, tool := range list.Result.Tools {
		if strings.Contains(tool.Name, "user") || strings.Contains(tool.Name, "organization") {
			t.Fatalf("administration tool %q is exposed", tool.Name)
		}
	}

	created := callTool(t, handler, token, "create_topology", map[string]any{"body": map[string]any{"name": "Core", "organizationId": vienna.ID}}, false)
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("create_topology answer = %v", created)
	}
	rack := callTool(t, handler, token, "create_rack", map[string]any{
		"topologyId": id, "revision": created["revision"], "body": map[string]any{"name": "R1", "heightU": 42, "color": "#336699"},
	}, false)
	racks, _ := rack["racks"].([]any)
	if len(racks) != 1 || rack["devices"] != nil || rack["revision"] == created["revision"] {
		t.Fatalf("create_rack must return only the new rack and revision, got %v", rack)
	}
	callTool(t, handler, token, "create_rack", map[string]any{
		"topologyId": id, "revision": created["revision"], "body": map[string]any{"name": "R2", "heightU": 42, "color": "#336699"},
	}, true) // a stale revision is a conflict the model can see and retry
	if read := callTool(t, handler, token, "get_topology", map[string]any{"topologyId": id}, false); len(read["racks"].([]any)) != 1 {
		t.Fatalf("get_topology racks = %v", read["racks"])
	}

	callTool(t, handler, token, "create_topology", map[string]any{"body": map[string]any{"name": "Other", "organizationId": berlin.ID}}, true)
	callTool(t, handler, token, "get_topology", map[string]any{"topologyId": ".."}, true)
	callTool(t, handler, token, "get_topology", map[string]any{}, true)

	if _, err := authManager.UpdateUser(t.Context(), user.ID, auth.UserUpdate{
		Access: auth.Access{Role: auth.RoleUser, OrganizationIDs: []string{vienna.ID}}, Disabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if response, _ := mcpPost(t, handler, token, "tools/list", nil); response.Code != http.StatusUnauthorized {
		t.Fatalf("disabled account status = %d, want 401", response.Code)
	}
	if len(authManager.APITokens(user.ID)) != 0 {
		t.Fatal("disabling an account must delete its API tokens")
	}
}

func TestMCPTransportRules(t *testing.T) {
	handler, authManager, _ := newAuthenticatedTestHandler(t, auth.Config{AdminUsername: "admin", AdminPassword: authTestPassword})
	admin := authManager.Users()[0]
	_, token, err := authManager.CreateAPIToken(t.Context(), admin.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	send := func(method, body string, headers map[string]string) *httptest.ResponseRecorder {
		request := httptest.NewRequestWithContext(t.Context(), method, "/mcp", strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+token)
		for name, value := range headers {
			request.Header.Set(name, value)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	for name, test := range map[string]struct {
		method, body string
		headers      map[string]string
		want         int
	}{
		"get":             {http.MethodGet, "", nil, http.StatusMethodNotAllowed},
		"foreign origin":  {http.MethodPost, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, map[string]string{"Origin": "https://evil.example"}, http.StatusForbidden},
		"unknown version": {http.MethodPost, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, map[string]string{"MCP-Protocol-Version": "1900-01-01"}, http.StatusBadRequest},
		"notification":    {http.MethodPost, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, nil, http.StatusAccepted},
		"not json":        {http.MethodPost, `nope`, nil, http.StatusBadRequest},
		"discover":        {http.MethodPost, `{"jsonrpc":"2.0","id":1,"method":"server/discover"}`, map[string]string{"MCP-Protocol-Version": "2026-07-28"}, http.StatusOK},
	} {
		if response := send(test.method, test.body, test.headers); response.Code != test.want {
			t.Errorf("%s status = %d, want %d: %s", name, response.Code, test.want, response.Body.String())
		}
	}
	if _, answer := mcpPost(t, handler, token, "tools/call", map[string]any{"name": "create_user"}); answer.Error == nil {
		t.Fatal("an unknown tool must be a protocol error")
	}
	if raw, _ := json.Marshal(mcpToolDefinitions); len(raw) > 60_000 {
		t.Fatalf("tool definitions grew to %d bytes; models read them on every session", len(raw))
	}
}

func TestAPITokenEndpointsNeedASessionAndRevoke(t *testing.T) {
	handler, authManager, _ := newAuthenticatedTestHandler(t, auth.Config{AdminUsername: "admin", AdminPassword: authTestPassword})
	admin := authManager.Users()[0]
	view, token, err := authManager.CreateAPIToken(t.Context(), admin.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	// An API token must not manage tokens or reach the REST API directly.
	for _, path := range []string{"/api/v1/auth/tokens", "/api/v1/topologies", "/api/v1/admin/users"} {
		request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
		request.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("%s with an API token = %d, want 401", path, response.Code)
		}
	}
	if _, _, err := authManager.CreateAPIToken(t.Context(), admin.ID, " "); err == nil {
		t.Fatal("an empty token name must be rejected")
	}
	if err := authManager.DeleteAPIToken(t.Context(), admin.ID, view.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := authManager.APITokenPrincipal(token); ok || len(authManager.APITokens(admin.ID)) != 0 {
		t.Fatal("a revoked token must stop working")
	}
}

func TestMCPPhotoUploadBecomesAMultipartForm(t *testing.T) {
	raw := json.RawMessage(`{"targetKind":"rack","targetId":"r1","photos":[{"filename":"a.png","data":"aGVsbG8="}]}`)
	tool := mcpTools[slices.IndexFunc(mcpTools, func(tool mcpTool) bool { return tool.name == "upload_photos" })]
	body, contentType, created, err := mcpBody(tool, raw)
	if err != nil || created != 1 || !strings.HasPrefix(contentType, "multipart/form-data") || !bytes.Contains(body, []byte("hello")) {
		t.Fatalf("mcpBody = %q, %q, %d, %v", body, contentType, created, err)
	}
	if _, _, _, err := mcpBody(tool, json.RawMessage(`{"photos":[{"filename":"a.png","data":"***"}]}`)); err == nil {
		t.Fatal("invalid base64 must be rejected")
	}
}
