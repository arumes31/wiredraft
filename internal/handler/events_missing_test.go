package handler

import (
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"wiredraft/internal/sse"
	"wiredraft/internal/store"
	webassets "wiredraft/web"
)

func TestEventStreamWithoutAuthRejectsUnknownTopology(t *testing.T) {
	t.Parallel()
	topologyStore, err := store.NewJSONStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	static, err := fs.Sub(webassets.Static, "static")
	if err != nil {
		t.Fatal(err)
	}
	broker := sse.NewBroker()
	t.Cleanup(broker.Close)
	handler := NewWithAuthMediaAndEntra(topologyStore, broker, slog.New(slog.DiscardHandler), static, nil, nil, nil)
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet,
		"/api/v1/topologies/00000000-0000-4000-8000-000000000000/events", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for a topology that does not exist", response.Code)
	}
}
