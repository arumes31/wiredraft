package handler

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"wiredraft/internal/auth"
	"wiredraft/internal/media"
	"wiredraft/internal/model"
	"wiredraft/internal/sse"
	"wiredraft/internal/store"
	webassets "wiredraft/web"
)

func TestDuplicateCopiesPhotosAndPreservesSource(t *testing.T) {
	t.Parallel()
	handler, directory := newPhotoTestHandler(t)
	source := requestTopology(t, handler, http.MethodPost, "/api/v1/topologies",
		map[string]string{"name": "Source", "template": "demo"}, http.StatusCreated)
	source = uploadTestPhotos(t, handler, source, model.PhotoTargetTopology, source.ID, "map.png")
	share := performTestJSONRequest(t, handler, http.MethodPost, "/api/v1/topologies/"+source.ID+"/shares",
		map[string]string{"name": "Source reviewers"})
	if share.Code != http.StatusCreated {
		t.Fatalf("create source share: %d %s", share.Code, share.Body.String())
	}
	source = requestTopology(t, handler, http.MethodGet, "/api/v1/topologies/"+source.ID, nil, http.StatusOK)
	response := duplicateRequest(t, handler, source, source.Revision)
	if response.Code != http.StatusCreated {
		t.Fatalf("duplicate: %d %s", response.Code, response.Body.String())
	}
	var duplicate model.Topology
	decodeResponse(t, response, &duplicate)
	if duplicate.ID == source.ID || duplicate.Revision != 1 || duplicate.Name != "Copy" || duplicate.OrganizationID != source.OrganizationID {
		t.Fatalf("invalid copy metadata: %#v", duplicate)
	}
	if len(duplicate.Devices) != len(source.Devices) || len(duplicate.Links) != len(source.Links) || len(duplicate.Photos) != 1 {
		t.Fatal("copy lost topology content")
	}
	if duplicate.Photos[0].TargetID != duplicate.ID || len(duplicate.ShareGrants) != 0 {
		t.Fatal("copy retained source map attachment or share reference")
	}
	sourceBytes, err := os.ReadFile(filepath.Join(directory, source.ID, source.Photos[0].ID+".png")) // #nosec G304 -- generated IDs inside t.TempDir.
	if err != nil {
		t.Fatal(err)
	}
	copyBytes, err := os.ReadFile(filepath.Join(directory, duplicate.ID, duplicate.Photos[0].ID+".png")) // #nosec G304 -- generated IDs inside t.TempDir.
	if err != nil || !bytes.Equal(sourceBytes, copyBytes) {
		t.Fatalf("photo copy differs: %v", err)
	}
	deleted := performTestJSONRequest(t, handler, http.MethodDelete, "/api/v1/topologies/"+duplicate.ID, nil)
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("delete copy: %d", deleted.Code)
	}
	if _, err := os.Stat(filepath.Join(directory, source.ID, source.Photos[0].ID+".png")); err != nil {
		t.Fatalf("deleting copy affected source photo: %v", err)
	}
	stored := requestTopology(t, handler, http.MethodGet, "/api/v1/topologies/"+source.ID, nil, http.StatusOK)
	if stored.Revision != source.Revision || stored.Name != source.Name {
		t.Fatal("duplication changed source")
	}
}

func TestDuplicateRespectsGuestOrganizationBoundary(t *testing.T) {
	t.Parallel()
	handler, _, topologyStore := newAuthenticatedTestHandler(t, auth.Config{
		AdminUsername: "admin", AdminPassword: authTestPassword, GuestEnabled: true,
	})
	privateMaps, err := topologyStore.List(t.Context())
	if err != nil || len(privateMaps) == 0 {
		t.Fatalf("private fixture: %v", err)
	}
	loginResponse := performJSONRequest(t, handler, http.MethodPost, "/api/v1/auth/guest", map[string]any{}, nil)
	cookie := loginResponse.Result().Cookies()[0]
	var login struct {
		Session auth.SessionView `json:"session"`
	}
	decodeResponse(t, loginResponse, &login)
	request := newJSONRequest(t, http.MethodPost, "/api/v1/topologies/"+privateMaps[0].ID+"/duplicate",
		map[string]string{"name": "Unauthorized copy"}, cookie)
	request.Header.Set("Origin", "http://example.com")
	request.Header.Set("X-CSRF-Token", login.Session.CSRFToken)
	request.Header.Set("If-Match", "\"rev-1\"")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNotFound {
		t.Fatalf("cross-organization duplicate: %d %s", response.Code, response.Body.String())
	}
	if after, err := topologyStore.List(t.Context()); err != nil || len(after) != len(privateMaps) {
		t.Fatal("unauthorized copy created a map")
	}
}

func TestGuestCannotDuplicatePhotoFiles(t *testing.T) {
	t.Parallel()
	topologyStore, err := store.NewJSONStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	createTestOrganization(t, topologyStore, auth.GuestOrganizationName)
	manager, err := auth.NewMemory(auth.Config{
		AdminUsername: "admin", AdminPassword: authTestPassword, GuestEnabled: true,
	}, testOrganizationRefs(t, topologyStore))
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	mediaStore, err := media.Open(directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := mediaStore.Close(); err != nil {
			t.Errorf("closing media store: %v", err)
		}
	})
	static, err := fs.Sub(webassets.Static, "static")
	if err != nil {
		t.Fatal(err)
	}
	handler := NewWithAuthMediaAndEntra(topologyStore, sse.NewBroker(), slog.New(slog.DiscardHandler), static, manager, mediaStore, nil)
	guest, err := manager.NewGuestSession("192.0.2.1:1")
	if err != nil {
		t.Fatal(err)
	}
	send := func(session auth.Session, source model.Topology, action, contentType string, body []byte) *httptest.ResponseRecorder {
		request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/topologies/"+source.ID+action, bytes.NewReader(body))
		request.Header.Set("Content-Type", contentType)
		request.Header.Set("If-Match", topologyRevisionETag(source.Revision))
		request.Header.Set("Origin", "http://example.com")
		request.Header.Set("X-CSRF-Token", session.CSRFToken)
		request.AddCookie(&http.Cookie{Name: sessionCookieName, Value: session.Token})
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	copyName := []byte(`{"name":"Copy"}`)

	admin := authenticateTestUser(t, manager, "admin", authTestPassword)
	created := performSessionJSONRequest(t, handler, admin, http.MethodPost, "/api/v1/topologies",
		map[string]string{"name": "Guest map", "organizationId": manager.GuestOrganizationID(), "template": "blank"})
	var source model.Topology
	decodeResponse(t, created, &source)
	if response := send(guest, source, "/duplicate", "application/json", copyName); response.Code != http.StatusCreated {
		t.Fatalf("guest copy without photos = %d, want 201; body = %s", response.Code, response.Body.String())
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for name, value := range map[string]string{"targetKind": string(model.PhotoTargetTopology), "targetId": source.ID} {
		if err := writer.WriteField(name, value); err != nil {
			t.Fatal(err)
		}
	}
	part, err := writer.CreateFormFile("photos", "map.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(testPNG(t)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	uploaded := send(admin, source, "/photos", writer.FormDataContentType(), body.Bytes())
	if uploaded.Code != http.StatusCreated {
		t.Fatalf("admin upload = %d; body = %s", uploaded.Code, uploaded.Body.String())
	}
	decodeResponse(t, uploaded, &source)

	if response := send(guest, source, "/duplicate", "application/json", copyName); response.Code != http.StatusForbidden {
		t.Fatalf("guest copy with photos = %d, want 403; body = %s", response.Code, response.Body.String())
	}
	files, err := filepath.Glob(filepath.Join(directory, "*", "*.png"))
	if err != nil || len(files) != 1 {
		t.Fatalf("photo files = %v (%v), want only the uploaded one", files, err)
	}
}

func TestDuplicateRejectsStaleRevisionAndMissingPhoto(t *testing.T) {
	t.Parallel()
	handler, directory := newPhotoTestHandler(t)
	source := requestTopology(t, handler, http.MethodPost, "/api/v1/topologies",
		map[string]string{"name": "Source", "template": "demo"}, http.StatusCreated)
	source = uploadTestPhotos(t, handler, source, model.PhotoTargetDevice, source.Devices[0].ID, "a.png", "b.png")
	if response := duplicateRequest(t, handler, source, source.Revision+1); response.Code != http.StatusConflict {
		t.Fatalf("stale revision status: %d", response.Code)
	}
	if err := os.Remove(filepath.Join(directory, source.ID, source.Photos[1].ID+".png")); err != nil {
		t.Fatal(err)
	}
	if response := duplicateRequest(t, handler, source, source.Revision); response.Code != http.StatusInternalServerError {
		t.Fatalf("missing photo status: %d", response.Code)
	}
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) != 1 || entries[0].Name() != source.ID {
		t.Fatalf("incomplete media copy remains: %v %v", entries, err)
	}
}

func duplicateRequest(t *testing.T, handler http.Handler, source model.Topology, revision uint64) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]string{"name": "Copy"})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
		"/api/v1/topologies/"+source.ID+"/duplicate", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("If-Match", topologyRevisionETag(revision))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}
