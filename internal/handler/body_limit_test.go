package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A whole-document save is bounded by the store's document cap, not the small
// limit of ordinary JSON requests, and an oversized body reports 413.
func TestReplaceTopologyBodyLimit(t *testing.T) {
	t.Parallel()
	handler := newTestHandler(t)
	topology := requestTopology(t, handler, http.MethodPost, "/api/v1/topologies", map[string]string{
		"name": "Large map", "template": "demo",
	}, http.StatusCreated)
	document, err := json.Marshal(topology)
	if err != nil {
		t.Fatal(err)
	}
	put := func(padding int) *httptest.ResponseRecorder {
		// Trailing whitespace grows the body without changing the document.
		body := append(bytes.Clone(document), bytes.Repeat([]byte(" "), padding)...)
		request := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/api/v1/topologies/"+topology.ID, bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("If-Match", topologyRevisionETag(topology.Revision))
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	if response := put(3 << 20); response.Code != http.StatusOK {
		t.Fatalf("3 MiB save status = %d, want 200; body = %s", response.Code, response.Body.String())
	}
	if response := put(maxTopologyRequestBody); response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized save status = %d, want 413; body = %s", response.Code, response.Body.String())
	}
}
