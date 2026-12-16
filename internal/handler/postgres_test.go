package handler

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"wiredraft/internal/model"
	"wiredraft/internal/sse"
	"wiredraft/internal/store"
	webassets "wiredraft/web"
)

// newPostgresTestHandler serves the API from the store production uses, on a
// fresh database next to WIREDRAFT_TEST_DATABASE_URL. The other handler tests
// run on the JSON store, which accepts input PostgreSQL rejects.
func newPostgresTestHandler(t *testing.T) http.Handler {
	t.Helper()
	adminURL := os.Getenv("WIREDRAFT_TEST_DATABASE_URL")
	if adminURL == "" {
		t.Skip("WIREDRAFT_TEST_DATABASE_URL is not set")
	}
	ctx := t.Context()
	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatalf("connecting to test server: %v", err)
	}
	t.Cleanup(func() { _ = admin.Close(context.Background()) })
	name := pgx.Identifier{fmt.Sprintf("wiredraft_handler_test_%d", time.Now().UnixNano())}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("creating test database: %v", err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
	})
	parsed, err := url.Parse(adminURL)
	if err != nil {
		t.Fatal(err)
	}
	parsed.Path = "/" + name[1:len(name)-1]
	pool, err := store.OpenDatabase(ctx, parsed.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := store.MigrateDatabase(pool); err != nil {
		t.Fatal(err)
	}
	topologies := store.NewPostgresStore(pool)
	if err := topologies.EnsureOrganizations(ctx, nil); err != nil {
		t.Fatal(err)
	}
	static, err := fs.Sub(webassets.Static, "static")
	if err != nil {
		t.Fatal(err)
	}
	return NewWithAuthMediaAndEntra(topologies, sse.NewBroker(), slog.New(slog.DiscardHandler), static, nil, nil, nil)
}

func TestPostgresRejectsBadInputWithoutServerErrors(t *testing.T) {
	handler := newPostgresTestHandler(t)
	topology := requestTopology(t, handler, http.MethodPost, "/api/v1/topologies", map[string]string{
		"name": "PostgreSQL input", "template": "demo",
	}, http.StatusCreated)

	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/topologies/abc", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNotFound {
		t.Errorf("GET with a malformed topology id = %d, want %d", response.Code, http.StatusNotFound)
	}

	// PostgreSQL cannot store NUL in text or jsonb.
	device := topology.Devices[0]
	response = performJSONRequest(t, handler, http.MethodPost, "/api/v1/topologies/"+topology.ID+"/comments", createCommentThreadRequest{
		Anchor: model.CommentAnchor{Kind: model.CommentAnchorDevice, TargetID: device.ID}, Author: "NOC", Body: "a\x00b",
	}, nil)
	if response.Code != http.StatusBadRequest {
		t.Errorf("comment with a NUL character = %d, want %d: %s", response.Code, http.StatusBadRequest, response.Body)
	}

	updated := requestTopology(t, handler, http.MethodPost, "/api/v1/topologies/"+topology.ID+"/comments", createCommentThreadRequest{
		Anchor: model.CommentAnchor{Kind: model.CommentAnchorDevice, TargetID: device.ID}, Author: "NOC", Body: "Stored",
	}, http.StatusCreated)
	if len(updated.CommentThreads) != 1 {
		t.Fatalf("comment threads = %d, want 1", len(updated.CommentThreads))
	}
	updated = requestTopology(t, handler, http.MethodDelete, "/api/v1/topologies/"+topology.ID+"/devices/"+device.ID, nil, http.StatusOK)
	if len(updated.CommentThreads) != 0 {
		t.Errorf("comment threads after deleting their device = %d, want 0", len(updated.CommentThreads))
	}
}
