package handler

import (
	"net/http"
	"testing"

	"wiredraft/internal/model"
)

func TestCommentAndDocumentationLinkRejectUnknownTargets(t *testing.T) {
	t.Parallel()
	handler := newTestHandler(t)
	topology := requestTopology(t, handler, http.MethodPost, "/api/v1/topologies", map[string]string{
		"name": "Unknown targets", "template": "demo",
	}, http.StatusCreated)
	const missing = "00000000-0000-4000-8000-000000000000"

	for path, body := range map[string]any{
		"/comments": createCommentThreadRequest{
			Anchor: model.CommentAnchor{Kind: model.CommentAnchorDevice, TargetID: missing}, Author: "NOC", Body: "Lost",
		},
		"/documentation-links": model.DocumentationLink{
			TargetKind: model.DocumentationTargetDevice, TargetID: missing, Label: "Runbook", URL: "https://docs.example.test/runbook",
		},
	} {
		response := performJSONRequest(t, handler, http.MethodPost, "/api/v1/topologies/"+topology.ID+path, body, nil)
		if response.Code != http.StatusBadRequest {
			t.Errorf("POST %s with an unknown target = %d, want %d: %s", path, response.Code, http.StatusBadRequest, response.Body)
		}
	}
	persisted := requestTopology(t, handler, http.MethodGet, "/api/v1/topologies/"+topology.ID, nil, http.StatusOK)
	if persisted.Revision != topology.Revision {
		t.Errorf("revision after rejected writes = %d, want %d", persisted.Revision, topology.Revision)
	}
}

func TestDeleteDeviceDeactivatesFarEndPorts(t *testing.T) {
	t.Parallel()
	handler := newTestHandler(t)
	topology := requestTopology(t, handler, http.MethodPost, "/api/v1/topologies", map[string]string{
		"name": "Device removal", "template": "demo",
	}, http.StatusCreated)
	link := topology.Links[0]
	if status := findTestPort(t, topology, link.TargetPortID).Status; status != model.PortStatusUp {
		t.Fatalf("far-end port status before delete = %q, want %q", status, model.PortStatusUp)
	}
	topology = requestTopology(
		t, handler, http.MethodDelete, "/api/v1/topologies/"+topology.ID+"/devices/"+link.SourceDeviceID, nil, http.StatusOK,
	)
	if status := findTestPort(t, topology, link.TargetPortID).Status; status != model.PortStatusDown {
		t.Errorf("far-end port status after deleting its peer device = %q, want %q", status, model.PortStatusDown)
	}
}
