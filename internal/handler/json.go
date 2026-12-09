package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
	"wiredraft/internal/model"
)

const maxRequestBody = 2 << 20

// maxTopologyRequestBody admits a whole document up to the store cap plus
// headroom for the indentation and spacing clients may add.
const maxTopologyRequestBody = model.MaxTopologyDocumentBytes + 4<<20

type errorResponse struct {
	Error string `json:"error"`
	Code  int    `json:"code"`
}

// uploadReadTimeout replaces the server-wide read timeout for bodies that may
// legitimately take longer than it on a slow uplink (photos, whole documents).
const uploadReadTimeout = 2 * time.Minute

// photoCommitTimeout bounds the commit that references freshly saved photos.
// With uploadReadTimeout it keeps every pending upload younger than
// media.SweepMinAge, so the orphan sweep of any instance never deletes a file
// whose commit can still land.
const photoCommitTimeout = 2 * time.Minute

// extendReadDeadline is best effort: writers that cannot set deadlines keep
// the server-wide timeout.
func extendReadDeadline(w http.ResponseWriter, timeout time.Duration) {
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(timeout))
}

func decodeJSON(w http.ResponseWriter, request *http.Request, destination any) error {
	return decodeJSONLimit(w, request, destination, maxRequestBody)
}

func decodeJSONLimit(w http.ResponseWriter, request *http.Request, destination any, limit int64) error {
	request.Body = http.MaxBytesReader(w, request.Body, limit)
	decoder := json.NewDecoder(request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return fmt.Errorf("decoding json body: %w", err)
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); errors.Is(err, io.EOF) {
		return nil
	} else if err != nil {
		return fmt.Errorf("checking json body: %w", err)
	}
	return errors.New("request body contains multiple json values")
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	if topology, ok := value.(model.Topology); ok {
		value = publicTopology(topology)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		panic(http.ErrAbortHandler)
	}
}

// publicTopology removes share-grant token digests from a topology before it
// leaves the server. Clients list shares through the shares endpoint, so the
// digests never need to reach browsers, event streams or exported files.
func publicTopology(topology model.Topology) model.Topology {
	topology.ShareGrants = nil
	return topology
}

// writeDecodeError reports an oversized body as 413 and anything else as 400.
func writeDecodeError(w http.ResponseWriter, err error, message string) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, "request body is too large")
		return
	}
	if _, mcp := w.(*mcpRecorder); mcp { // name the unknown or mistyped field for the model
		message += ": " + err.Error()
	}
	writeError(w, http.StatusBadRequest, message)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, errorResponse{Error: message, Code: status})
}
