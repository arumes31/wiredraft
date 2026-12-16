// Package handler exposes the versioned HTTP API and embedded web application.
package handler

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"wiredraft/internal/auth"
	"wiredraft/internal/media"
	"wiredraft/internal/model"
	"wiredraft/internal/sse"
	"wiredraft/internal/store"
)

// Server coordinates HTTP handlers with persistence and event delivery.
type Server struct {
	store  store.Store
	broker *sse.Broker
	logger *slog.Logger
	static fs.FS
	auth   *auth.Manager
	entra  entraAuthenticator
	media  *media.Store
	// directoryMu orders topology writes against directory changes (accounts,
	// grants, organizations). Topology writes share it, because per-topology
	// consistency comes from the store's row lock, so writes in different
	// organizations never wait on each other; directory changes take it
	// exclusively.
	directoryMu sync.RWMutex

	streamMu       sync.Mutex
	sessionStreams map[string]int

	forwardedWarning sync.Once
	createMu         sync.Mutex
	staticETags      sync.Map     // static path -> strong ETag; the embedded FS never changes
	routes           http.Handler // the route table, for MCP tools that run REST routes in-process
}

// maxSessionEventStreams bounds concurrent event streams per login session.
const maxSessionEventStreams = 8

// maxGuestEventStreams keeps anonymous sessions from filling the broker: the
// default 1024 guest sessions then hold at most three quarters of its 4096
// slots. Three covers a few open tabs; a tab over the limit gets no live sync.
const maxGuestEventStreams = 3

// eventWriteTimeout frees the slot of a client that stopped reading.
const eventWriteTimeout = 30 * time.Second

// computationDeadline bounds analysis-style requests. The server sets no global
// WriteTimeout because event streams are long-lived, so these routes get their
// own limit.
const computationDeadline = 30 * time.Second

func withComputationDeadline(next http.HandlerFunc) http.HandlerFunc {
	limited := http.TimeoutHandler(next, computationDeadline, `{"error":"analysis timed out","code":503}`)
	return limited.ServeHTTP
}

// Share links always expire: defaultShareLifetime applies when the client sets
// no expiry and maxShareLifetime caps any requested expiry.
const (
	defaultShareLifetime = 90 * 24 * time.Hour
	maxShareLifetime     = 365 * 24 * time.Hour
)

type entraAuthenticator interface {
	Begin(context.Context, string) (auth.EntraStart, error)
	Complete(context.Context, string, string, string) (auth.ExternalIdentity, error)
}

// NewWithAuthMediaAndEntra creates the complete authenticated application
// handler with protected photos and optional Microsoft Entra login.
func NewWithAuthMediaAndEntra(
	topologyStore store.Store,
	broker *sse.Broker,
	logger *slog.Logger,
	static fs.FS,
	authManager *auth.Manager,
	mediaStore *media.Store,
	entraProvider *auth.EntraProvider,
) http.Handler {
	var authenticator entraAuthenticator
	if entraProvider != nil {
		authenticator = entraProvider
	}
	return newHandler(topologyStore, broker, logger, static, authManager, mediaStore, authenticator)
}

func newHandler(
	topologyStore store.Store,
	broker *sse.Broker,
	logger *slog.Logger,
	static fs.FS,
	authManager *auth.Manager,
	mediaStore *media.Store,
	entraProvider entraAuthenticator,
) http.Handler {
	server := &Server{
		store: topologyStore, broker: broker, logger: logger, static: static,
		auth: authManager, entra: entraProvider, media: mediaStore,
	}
	mux := http.NewServeMux()
	server.routes = mux
	mux.HandleFunc("GET /api/v1/health", server.health)
	if authManager != nil {
		mux.HandleFunc("GET /api/v1/auth/status", server.authStatus)
		mux.HandleFunc("POST /api/v1/auth/login", server.sameOrigin(server.login))
		mux.HandleFunc("POST /api/v1/auth/totp", server.sameOrigin(server.verifyTOTP))
		mux.HandleFunc("POST /api/v1/auth/setup", server.sameOrigin(server.completeTOTPSetup))
		mux.HandleFunc("POST /api/v1/auth/recovery", server.sameOrigin(server.verifyRecoveryCode))
		mux.HandleFunc("POST /api/v1/auth/guest", server.sameOrigin(server.guestLogin))
		if entraProvider != nil {
			mux.HandleFunc("GET /api/v1/auth/entra/start", server.sameOrigin(server.entraStart))
			mux.HandleFunc("GET /api/v1/auth/entra/callback", server.entraCallback)
		}
		mux.HandleFunc("POST /api/v1/auth/logout", server.protected(server.logout))
		mux.HandleFunc("GET /api/v1/auth/tokens", server.protected(server.listAPITokens))
		mux.HandleFunc("POST /api/v1/auth/tokens", server.protected(server.createAPIToken))
		mux.HandleFunc("DELETE /api/v1/auth/tokens/{tokenId}", server.protected(server.deleteAPIToken))
		mux.HandleFunc("POST /mcp", server.mcp)
		mux.HandleFunc("GET /mcp", mcpNotAllowed)
		mux.HandleFunc("DELETE /mcp", mcpNotAllowed)
		mux.HandleFunc("GET /api/v1/admin/users", server.adminOnly(server.listUsers))
		mux.HandleFunc("POST /api/v1/admin/users", server.adminOnly(server.createUser))
		mux.HandleFunc("PUT /api/v1/admin/users/{userId}", server.adminOnly(server.updateUser))
		mux.HandleFunc("DELETE /api/v1/admin/users/{userId}", server.adminOnly(server.deleteUser))
		mux.HandleFunc("GET /api/v1/admin/organizations", server.adminOnly(server.listOrganizations))
		mux.HandleFunc("POST /api/v1/admin/organizations", server.adminOnly(server.createOrganization))
		mux.HandleFunc("PUT /api/v1/admin/organizations/{organizationId}", server.adminOnly(server.updateOrganization))
		mux.HandleFunc("DELETE /api/v1/admin/organizations/{organizationId}", server.adminOnly(server.deleteOrganization))
	}
	protected := func(pattern string, handler http.HandlerFunc) {
		if authManager != nil {
			handler = server.protected(handler)
		}
		mux.HandleFunc(pattern, handler)
	}
	protected("GET /api/v1/topologies", server.listTopologies)
	protected("POST /api/v1/topologies", server.createTopology)
	protected("GET /api/v1/diagnostics", server.diagnostics)
	protected("POST /api/v1/topologies/{id}/duplicate", server.duplicateTopology)
	protected("GET /api/v1/topologies/{id}", server.getTopology)
	protected("PUT /api/v1/topologies/{id}", server.replaceTopology)
	protected("DELETE /api/v1/topologies/{id}", server.deleteTopology)
	protected("POST /api/v1/topologies/{id}/photos", server.uploadPhotos)
	protected("GET /api/v1/topologies/{id}/photos/{photoId}", server.getPhoto)
	protected("PUT /api/v1/topologies/{id}/photos/{photoId}", server.updatePhoto)
	protected("DELETE /api/v1/topologies/{id}/photos/{photoId}", server.deletePhoto)
	protected("POST /api/v1/topologies/{id}/racks", server.createRack)
	protected("PUT /api/v1/topologies/{id}/racks/{rackId}", server.updateRack)
	protected("DELETE /api/v1/topologies/{id}/racks/{rackId}", server.deleteRack)
	protected("POST /api/v1/topologies/{id}/devices", server.createDevice)
	protected("PUT /api/v1/topologies/{id}/devices/{deviceId}", server.updateDevice)
	protected("DELETE /api/v1/topologies/{id}/devices/{deviceId}", server.deleteDevice)
	protected("PUT /api/v1/topologies/{id}/ports/{portId}", server.updatePort)
	protected("POST /api/v1/topologies/{id}/links", server.createLink)
	protected("POST /api/v1/topologies/{id}/links/bulk", server.createLinks)
	protected("PUT /api/v1/topologies/{id}/links/{linkId}/configuration", server.configureLink)
	protected("PUT /api/v1/topologies/{id}/links/{linkId}/media", server.updateLinkMedia)
	protected("PUT /api/v1/topologies/{id}/links/{linkId}/direction", server.setLinkDirection)
	protected("PUT /api/v1/topologies/{id}/links/{linkId}/endpoint", server.repatchLink)
	protected("DELETE /api/v1/topologies/{id}/links/{linkId}", server.deleteLink)
	protected("POST /api/v1/topologies/{id}/link-groups", server.createLinkGroup)
	protected("PUT /api/v1/topologies/{id}/link-groups/{groupId}", server.updateLinkGroup)
	protected("DELETE /api/v1/topologies/{id}/link-groups/{groupId}", server.deleteLinkGroup)
	protected("POST /api/v1/topologies/{id}/switch-systems", server.createSwitchSystem)
	protected("PUT /api/v1/topologies/{id}/switch-systems/{systemId}", server.updateSwitchSystem)
	protected("DELETE /api/v1/topologies/{id}/switch-systems/{systemId}", server.deleteSwitchSystem)
	protected("POST /api/v1/topologies/{id}/firewall-clusters", server.createFirewallCluster)
	protected("PUT /api/v1/topologies/{id}/firewall-clusters/{clusterId}", server.updateFirewallCluster)
	protected("DELETE /api/v1/topologies/{id}/firewall-clusters/{clusterId}", server.deleteFirewallCluster)
	protected("GET /api/v1/topologies/{id}/vlans", server.listVLANs)
	protected("POST /api/v1/topologies/{id}/vlans", server.createVLAN)
	protected("PUT /api/v1/topologies/{id}/vlans/{vlanId}", server.updateVLAN)
	protected("DELETE /api/v1/topologies/{id}/vlans/{vlanId}", server.deleteVLAN)
	protected("GET /api/v1/topologies/{id}/analysis", withComputationDeadline(server.analysis))
	protected("GET /api/v1/topologies/{id}/trace", withComputationDeadline(server.trace))
	protected("GET /api/v1/topologies/{id}/events", server.events)
	protected("GET /api/v1/topologies/{id}/comments", server.listCommentThreads)
	protected("POST /api/v1/topologies/{id}/comments", server.createCommentThread)
	protected("POST /api/v1/topologies/{id}/comments/{threadId}/replies", server.createCommentReply)
	protected("PUT /api/v1/topologies/{id}/comments/{threadId}", server.updateCommentThread)
	protected("DELETE /api/v1/topologies/{id}/comments/{threadId}", server.deleteCommentThread)
	protected("GET /api/v1/topologies/{id}/documentation-links", server.listDocumentationLinks)
	protected("POST /api/v1/topologies/{id}/documentation-links", server.createDocumentationLink)
	protected("DELETE /api/v1/topologies/{id}/documentation-links/{linkId}", server.deleteDocumentationLink)
	protected("GET /api/v1/topologies/{id}/shares", server.listShareGrants)
	protected("POST /api/v1/topologies/{id}/shares", server.createShareGrant)
	protected("DELETE /api/v1/topologies/{id}/shares/{shareId}", server.deleteShareGrant)
	mux.HandleFunc("GET /api/v1/shared/{id}/{token}", server.getSharedTopology)
	if authManager != nil {
		mux.HandleFunc("GET /login", server.loginPage)
	}
	mux.HandleFunc("GET /{path...}", server.staticFile)
	return middleware(mux, logger, authManager != nil && authManager.CookieSecure())
}

func (s *Server) health(w http.ResponseWriter, request *http.Request) {
	if checker, ok := s.store.(interface{ Ping(context.Context) error }); ok {
		if err := checker.Ping(request.Context()); err != nil {
			s.fail(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) listTopologies(w http.ResponseWriter, request *http.Request) {
	summaries, err := s.store.List(request.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	if s.auth != nil {
		principal := principalFromRequest(request)
		summaries = slices.DeleteFunc(summaries, func(summary model.Summary) bool {
			return !s.auth.CanAccessTopology(principal, summary.ID, summary.OrganizationID)
		})
	}
	writeJSON(w, http.StatusOK, summaries)
}

type createTopologyRequest struct {
	Name           string `json:"name"`
	OrganizationID string `json:"organizationId"`
	Organization   string `json:"organization"`
	Location       string `json:"location"`
	Template       string `json:"template"`
}

func (s *Server) createTopology(w http.ResponseWriter, request *http.Request) {
	var input createTopologyRequest
	if err := decodeJSON(w, request, &input); err != nil {
		writeDecodeError(w, err, "invalid json body")
		return
	}
	var topology model.Topology
	var err error
	if strings.EqualFold(input.Template, "demo") {
		topology, err = model.NewDemo()
	} else {
		topology, err = newBlankTopology(input.Name)
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	if strings.TrimSpace(input.Name) != "" {
		topology.Name = strings.TrimSpace(input.Name)
	}
	topology.Location = strings.TrimSpace(input.Location)
	principal := principalFromRequest(request)
	if s.auth != nil {
		s.directoryMu.RLock()
		defer s.directoryMu.RUnlock()
		session, authenticated := s.sessionFromRequest(request)
		if !authenticated {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		principal = session.Principal
	}
	organizationID := input.OrganizationID
	organizationName := input.Organization
	if s.auth != nil && principal.IsGuest() {
		organizationID = s.auth.GuestOrganizationID()
		organizationName = ""
		if topology.Location == "" {
			topology.Location = "Guest Workspace"
		}
	}
	organization, err := s.resolveOrganization(
		request.Context(), organizationID, organizationName, s.auth == nil || !principal.IsGuest(),
	)
	if err != nil {
		s.fail(w, err)
		return
	}
	topology.OrganizationID = organization.ID
	topology.Organization = organization.Name
	// Re-read the session: it may have been revoked while the organization
	// was being resolved.
	if s.auth != nil {
		session, authenticated := s.sessionFromRequest(request)
		if !authenticated {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		if !s.auth.CanCreateInOrganization(session.Principal, topology.OrganizationID) {
			writeError(w, http.StatusForbidden, "organization access denied")
			return
		}
	}
	// createMu makes the capacity count and the insert one step, so concurrent
	// creates cannot all observe a count below the cap.
	s.createMu.Lock()
	defer s.createMu.Unlock()
	if !s.organizationHasCapacity(w, request, topology.OrganizationID) {
		return
	}
	created, err := s.store.Create(request.Context(), topology)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

// shareExpiry returns when a grant stops working. Grants created before expiry
// became mandatory have none stored; they expire maxShareLifetime after
// creation instead of staying valid indefinitely.
func shareExpiry(share model.ShareGrant) time.Time {
	if share.ExpiresAt != nil {
		return *share.ExpiresAt
	}
	return share.CreatedAt.Add(maxShareLifetime)
}

// maxOrganizationTopologies bounds how many maps, and so how much attached
// media, one organization can accumulate on the shared server.
const maxOrganizationTopologies = 1000

func (s *Server) organizationHasCapacity(w http.ResponseWriter, request *http.Request, organizationID string) bool {
	summaries, err := s.store.List(request.Context())
	if err != nil {
		s.fail(w, err)
		return false
	}
	count := 0
	for _, summary := range summaries {
		if summary.OrganizationID == organizationID {
			count++
		}
	}
	if count >= maxOrganizationTopologies {
		writeError(w, http.StatusConflict, fmt.Sprintf("organization may contain at most %d maps", maxOrganizationTopologies))
		return false
	}
	return true
}

func (s *Server) getTopology(w http.ResponseWriter, request *http.Request) {
	topology, err := s.getAuthorizedTopology(request, request.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("ETag", topologyRevisionETag(topology.Revision))
	writeJSON(w, http.StatusOK, topology)
}

func (s *Server) getAuthorizedTopology(request *http.Request, id string) (model.Topology, error) {
	topology, err := s.store.Get(request.Context(), id)
	if err != nil {
		return model.Topology{}, err
	}
	if !s.authorizedTopologySnapshot(request, topology) {
		return model.Topology{}, store.ErrNotFound
	}
	return topology, nil
}

func (s *Server) replaceTopology(w http.ResponseWriter, request *http.Request) {
	// A whole-document replace must name the revision it was built from, so a
	// stale client copy can never silently overwrite newer server state.
	if strings.TrimSpace(request.Header.Get("If-Match")) == "" {
		writeError(w, http.StatusPreconditionRequired, "If-Match revision is required")
		return
	}
	extendReadDeadline(w, uploadReadTimeout)
	var input model.Topology
	if err := decodeJSONLimit(w, request, &input, maxTopologyRequestBody); err != nil {
		writeDecodeError(w, err, "invalid topology")
		return
	}
	id := request.PathValue("id")
	principal := principalFromRequest(request)
	var requestedOrganization *store.Organization
	if !principal.IsGuest() && (strings.TrimSpace(input.OrganizationID) != "" || strings.TrimSpace(input.Organization) != "") {
		organization, err := s.resolveOrganization(
			request.Context(), input.OrganizationID, input.Organization, false,
		)
		if err != nil {
			s.fail(w, err)
			return
		}
		if s.auth != nil && !s.auth.CanCreateInOrganization(principal, organization.ID) {
			writeError(w, http.StatusForbidden, "organization access denied")
			return
		}
		requestedOrganization = &organization
		currentOrganizationID, err := s.store.TopologyOrganizationID(request.Context(), id)
		if err != nil {
			s.fail(w, err)
			return
		}
		// Before the capacity answer, which would otherwise reveal that a map
		// the caller cannot see exists.
		if !s.sessionMayAccess(request, id, currentOrganizationID) {
			s.fail(w, store.ErrNotFound)
			return
		}
		if currentOrganizationID != organization.ID {
			// createMu is released before the write: mutate takes directoryMu,
			// and creates take directoryMu before createMu. The cap is a soft
			// limit, so concurrent moves may pass it by a few maps.
			s.createMu.Lock()
			hasCapacity := s.organizationHasCapacity(w, request, organization.ID)
			s.createMu.Unlock()
			if !hasCapacity {
				return
			}
		}
	}
	updated, err := s.mutate(request, id, func(current *model.Topology) error {
		if requestedOrganization != nil && s.auth != nil {
			session, authenticated := s.sessionFromRequest(request)
			if !authenticated || !s.auth.CanCreateInOrganization(session.Principal, requestedOrganization.ID) {
				return auth.ErrForbidden
			}
		}
		if input.ID != id {
			return fmt.Errorf("%w: topology id does not match request path", store.ErrInvalid)
		}
		createdAt := current.CreatedAt
		organizationID := current.OrganizationID
		organization := current.Organization
		photos := current.Photos
		// Share grants are server-owned authority records: only the shares
		// endpoints mint or revoke them. Keeping the stored set stops undo,
		// backup import or any client body from resurrecting a revoked token.
		shareGrants := current.ShareGrants
		// Comment threads are likewise managed only by the comment endpoints,
		// which bind authorship to the session.
		commentThreads := current.CommentThreads
		*current = input
		current.CreatedAt = createdAt
		current.Photos = photos
		current.ShareGrants = shareGrants
		current.CommentThreads = commentThreads
		if requestedOrganization != nil && requestedOrganization.ID != organizationID {
			// Anonymous links issued under the previous organization must not
			// keep exposing the map after it moves.
			current.ShareGrants = nil
		}
		if requestedOrganization == nil {
			current.OrganizationID = organizationID
			current.Organization = organization
		} else {
			current.OrganizationID = requestedOrganization.ID
			current.Organization = requestedOrganization.Name
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, auth.ErrForbidden) {
			writeError(w, http.StatusForbidden, "organization access denied")
			return
		}
		s.fail(w, err)
		return
	}
	s.publish(id, "topology_updated", updated)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) deleteTopology(w http.ResponseWriter, request *http.Request) {
	id := request.PathValue("id")
	expectedRevision, err := parseExpectedRevision(request.Header.Get("If-Match"))
	if err != nil {
		s.fail(w, fmt.Errorf("%w: %w", store.ErrInvalid, err))
		return
	}
	s.directoryMu.RLock()
	defer s.directoryMu.RUnlock()
	if err := s.store.DeleteAtRevision(request.Context(), id, expectedRevision, func(topology model.Topology) error {
		if !s.authorizedTopologySnapshot(request, topology) {
			return store.ErrNotFound
		}
		return nil
	}); err != nil {
		s.fail(w, err)
		return
	}
	if s.media != nil {
		if err := s.media.RemoveTopology(id); err != nil {
			s.logger.Error("removing deleted map media", "topology_id", id, "error", err)
		}
	}
	s.logger.Info("map deleted", "event", "topology_deleted", "user_id", principalFromRequest(request).UserID, "topology_id", id)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) createRack(w http.ResponseWriter, request *http.Request) {
	var rack model.Rack
	if err := decodeJSON(w, request, &rack); err != nil {
		writeDecodeError(w, err, "invalid rack")
		return
	}
	if rack.ID == "" {
		id, err := model.NewID()
		if err != nil {
			s.fail(w, err)
			return
		}
		rack.ID = id
	}
	id := request.PathValue("id")
	updated, err := s.mutate(request, id, func(topology *model.Topology) error {
		topology.Racks = append(topology.Racks, rack)
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(id, "rack_created", updated)
	writeJSON(w, http.StatusCreated, updated)
}

func (s *Server) updateRack(w http.ResponseWriter, request *http.Request) {
	var rack model.Rack
	if err := decodeJSON(w, request, &rack); err != nil {
		writeDecodeError(w, err, "invalid rack")
		return
	}
	rack.ID = request.PathValue("rackId")
	id := request.PathValue("id")
	updated, err := s.mutate(request, id, func(topology *model.Topology) error {
		index := slices.IndexFunc(topology.Racks, func(current model.Rack) bool { return current.ID == rack.ID })
		if index < 0 {
			return store.ErrNotFound
		}
		topology.Racks[index] = rack
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(id, "rack_updated", updated)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) deleteRack(w http.ResponseWriter, request *http.Request) {
	id := request.PathValue("id")
	rackID := request.PathValue("rackId")
	updated, err := s.mutate(request, id, func(topology *model.Topology) error {
		index := slices.IndexFunc(topology.Racks, func(rack model.Rack) bool { return rack.ID == rackID })
		if index < 0 {
			return store.ErrNotFound
		}
		rack := topology.Racks[index]
		for deviceIndex := range topology.Devices {
			device := &topology.Devices[deviceIndex]
			if device.RackID != rackID {
				continue
			}
			device.PositionX, device.PositionY = mountedDevicePosition(rack, *device)
			device.RackID = ""
			device.RoomID = rack.RoomID
			device.RackUnit = 0
			device.RackFace = ""
		}
		topology.Racks = append(topology.Racks[:index], topology.Racks[index+1:]...)
		pruneAttachedPlanReferences(topology)
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(id, "rack_deleted", updated)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) createDevice(w http.ResponseWriter, request *http.Request) {
	var device model.Device
	if err := decodeJSON(w, request, &device); err != nil {
		writeDecodeError(w, err, "invalid device")
		return
	}
	if err := ensureDeviceIDs(&device); err != nil {
		s.fail(w, err)
		return
	}
	id := request.PathValue("id")
	updated, err := s.mutate(request, id, func(topology *model.Topology) error {
		topology.Devices = append(topology.Devices, device)
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(id, "device_created", updated)
	writeJSON(w, http.StatusCreated, updated)
}

func (s *Server) updateDevice(w http.ResponseWriter, request *http.Request) {
	var device model.Device
	if err := decodeJSON(w, request, &device); err != nil {
		writeDecodeError(w, err, "invalid device")
		return
	}
	device.ID = request.PathValue("deviceId")
	id := request.PathValue("id")
	updated, err := s.mutate(request, id, func(topology *model.Topology) error {
		for index := range topology.Devices {
			if topology.Devices[index].ID == device.ID {
				if err := ensureDeviceIDs(&device); err != nil {
					return err
				}
				topology.Devices[index] = device
				return nil
			}
		}
		return store.ErrNotFound
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(id, "device_moved", updated)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) deleteDevice(w http.ResponseWriter, request *http.Request) {
	id := request.PathValue("id")
	deviceID := request.PathValue("deviceId")
	updated, err := s.mutate(request, id, func(topology *model.Topology) error {
		index := slices.IndexFunc(topology.Devices, func(device model.Device) bool { return device.ID == deviceID })
		if index < 0 {
			return store.ErrNotFound
		}
		topology.Devices = append(topology.Devices[:index], topology.Devices[index+1:]...)
		var removedLinks []model.Link
		links := topology.Links[:0]
		for _, link := range topology.Links {
			if link.SourceDeviceID != deviceID && link.TargetDeviceID != deviceID {
				links = append(links, link)
			} else {
				removedLinks = append(removedLinks, link)
			}
		}
		topology.Links = links
		for _, removedLink := range removedLinks {
			deactivateUnlinkedEndpointPorts(topology, removedLink)
		}
		pruneLinkGroups(topology)
		pruneSwitchSystems(topology)
		pruneFirewallClusters(topology)
		pruneAttachedPlanReferences(topology)
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(id, "device_deleted", updated)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) updatePort(w http.ResponseWriter, request *http.Request) {
	var input model.Port
	if err := decodeJSON(w, request, &input); err != nil {
		writeDecodeError(w, err, "invalid port")
		return
	}
	portID := request.PathValue("portId")
	input.ID = portID
	id := request.PathValue("id")
	updated, err := s.mutate(request, id, func(topology *model.Topology) error {
		for deviceIndex := range topology.Devices {
			for portIndex := range topology.Devices[deviceIndex].Ports {
				port := &topology.Devices[deviceIndex].Ports[portIndex]
				if port.ID == portID {
					input.DeviceID = topology.Devices[deviceIndex].ID
					input.PortIndex = port.PortIndex
					*port = input
					return nil
				}
			}
		}
		return store.ErrNotFound
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(id, "port_updated", updated)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) createLink(w http.ResponseWriter, request *http.Request) {
	var link model.Link
	if err := decodeJSON(w, request, &link); err != nil {
		writeDecodeError(w, err, "invalid link")
		return
	}
	if link.ID == "" {
		var err error
		link.ID, err = model.NewID()
		if err != nil {
			s.fail(w, err)
			return
		}
	}
	id := request.PathValue("id")
	updated, err := s.mutate(request, id, func(topology *model.Topology) error {
		topology.Links = append(topology.Links, link)
		activateLinkEndpointPorts(topology, link)
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(id, "link_created", updated)
	writeJSON(w, http.StatusCreated, updated)
}

const maximumBulkLinks = 96

type createLinksRequest struct {
	Links []model.Link `json:"links"`
}

// createLinks adds a physical range mapping as one topology mutation. If one
// endpoint is invalid or occupied, validation rejects the complete batch.
func (s *Server) createLinks(w http.ResponseWriter, request *http.Request) {
	var input createLinksRequest
	if err := decodeJSON(w, request, &input); err != nil {
		writeDecodeError(w, err, "invalid link batch")
		return
	}
	if len(input.Links) == 0 || len(input.Links) > maximumBulkLinks {
		writeError(w, http.StatusBadRequest, "link batch must contain between 1 and 96 cables")
		return
	}
	for index := range input.Links {
		if input.Links[index].ID != "" {
			continue
		}
		id, err := model.NewID()
		if err != nil {
			s.fail(w, err)
			return
		}
		input.Links[index].ID = id
	}

	id := request.PathValue("id")
	updated, err := s.mutate(request, id, func(topology *model.Topology) error {
		topology.Links = append(topology.Links, input.Links...)
		for _, link := range input.Links {
			activateLinkEndpointPorts(topology, link)
		}
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(id, "links_created", updated)
	writeJSON(w, http.StatusCreated, updated)
}

func activateLinkEndpointPorts(topology *model.Topology, link model.Link) {
	frontPortIDs := make(map[string]struct{}, 2)
	if link.EffectiveSourceSide() == model.LinkEndpointSideFront {
		frontPortIDs[link.SourcePortID] = struct{}{}
	}
	if link.EffectiveTargetSide() == model.LinkEndpointSideFront {
		frontPortIDs[link.TargetPortID] = struct{}{}
	}
	for deviceIndex := range topology.Devices {
		for portIndex := range topology.Devices[deviceIndex].Ports {
			port := &topology.Devices[deviceIndex].Ports[portIndex]
			if _, connected := frontPortIDs[port.ID]; connected {
				port.Status = model.PortStatusUp
			}
		}
	}
}

// maxLinkConfigurationVLANEntries caps the VLAN IDs one grouped link
// configuration writes across all member endpoints and links.
const maxLinkConfigurationVLANEntries = 1 << 20

type linkConfigurationRequest struct {
	Mode         model.PortMode `json:"mode"`
	NativeVLAN   int            `json:"nativeVlan"`
	AllowedVLANs []int          `json:"allowedVlans"`
	CableType    string         `json:"cableType,omitempty"`
}

func (s *Server) configureLink(w http.ResponseWriter, request *http.Request) {
	var input linkConfigurationRequest
	if err := decodeJSON(w, request, &input); err != nil {
		writeDecodeError(w, err, "invalid link configuration")
		return
	}
	id := request.PathValue("id")
	linkID := request.PathValue("linkId")
	updated, err := s.mutate(request, id, func(topology *model.Topology) error {
		return applyLinkConfiguration(topology, linkID, input)
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(id, "link_configured", updated)
	writeJSON(w, http.StatusOK, updated)
}

func applyLinkConfiguration(
	topology *model.Topology,
	linkID string,
	input linkConfigurationRequest,
) error {
	selectedLinkIndex := slices.IndexFunc(topology.Links, func(link model.Link) bool { return link.ID == linkID })
	if selectedLinkIndex < 0 {
		return store.ErrNotFound
	}
	if topology.Links[selectedLinkIndex].IsRearPanelConnection() {
		return fmt.Errorf("%w: rear panel mappings do not carry switchport configuration", store.ErrInvalid)
	}
	if !slices.Contains([]model.PortMode{model.PortModeAccess, model.PortModeTrunk, model.PortModeHybrid}, input.Mode) {
		return fmt.Errorf("%w: unsupported link port mode %q", store.ErrInvalid, input.Mode)
	}

	allowedVLANs := slices.Clone(input.AllowedVLANs)
	slices.Sort(allowedVLANs)
	allowedVLANs = slices.Compact(allowedVLANs)
	allowedVLANs = slices.DeleteFunc(allowedVLANs, func(vlanID int) bool {
		return vlanID == input.NativeVLAN
	})
	if input.Mode == model.PortModeAccess {
		allowedVLANs = []int{}
	}
	// Reject unknown VLANs before the list is copied to every group member, so
	// the canonical list is bounded by the topology's own VLAN set.
	knownVLANs := make(map[int]struct{}, len(topology.VLANs))
	for _, vlan := range topology.VLANs {
		knownVLANs[vlan.ID] = struct{}{}
	}
	if _, exists := knownVLANs[input.NativeVLAN]; !exists {
		return fmt.Errorf("%w: native vlan %d does not exist", store.ErrInvalid, input.NativeVLAN)
	}
	for _, vlanID := range allowedVLANs {
		if _, exists := knownVLANs[vlanID]; !exists {
			return fmt.Errorf("%w: allowed vlan %d does not exist", store.ErrInvalid, vlanID)
		}
	}

	targetLinkIDs := []string{linkID}
	for _, group := range topology.LinkGroups {
		if slices.Contains(group.LinkIDs, linkID) {
			targetLinkIDs = slices.Clone(group.LinkIDs)
			break
		}
	}

	linksByID := make(map[string]int, len(topology.Links))
	for index, link := range topology.Links {
		linksByID[link.ID] = index
	}
	linkIndexes := make([]int, 0, len(targetLinkIDs))
	portIDs := make(map[string]struct{}, len(targetLinkIDs)*2)
	for _, targetLinkID := range targetLinkIDs {
		index, exists := linksByID[targetLinkID]
		if !exists {
			return fmt.Errorf("%w: link group member %q does not exist", store.ErrInvalid, targetLinkID)
		}
		linkIndexes = append(linkIndexes, index)
		link := topology.Links[index]
		portIDs[link.SourcePortID] = struct{}{}
		portIDs[link.TargetPortID] = struct{}{}
	}

	type portLocation struct {
		deviceIndex int
		portIndex   int
	}
	portLocations := make([]portLocation, 0, len(portIDs))
	for deviceIndex := range topology.Devices {
		for portIndex := range topology.Devices[deviceIndex].Ports {
			portID := topology.Devices[deviceIndex].Ports[portIndex].ID
			if _, exists := portIDs[portID]; exists {
				portLocations = append(portLocations, portLocation{deviceIndex: deviceIndex, portIndex: portIndex})
			}
		}
	}
	if len(portLocations) != len(portIDs) {
		return fmt.Errorf("%w: link group endpoints are incomplete", store.ErrInvalid)
	}
	copies := (len(portLocations) + len(linkIndexes)) * (len(allowedVLANs) + 1)
	if copies > maxLinkConfigurationVLANEntries {
		return fmt.Errorf("%w: link group configuration exceeds %d vlan assignments", store.ErrInvalid, maxLinkConfigurationVLANEntries)
	}

	for _, location := range portLocations {
		port := &topology.Devices[location.deviceIndex].Ports[location.portIndex]
		port.Mode = input.Mode
		port.NativeVLAN = input.NativeVLAN
		port.AllowedVLANs = slices.Clone(allowedVLANs)
	}
	for _, linkIndex := range linkIndexes {
		link := &topology.Links[linkIndex]
		if strings.TrimSpace(input.CableType) != "" {
			link.CableType = strings.TrimSpace(input.CableType)
		}
		link.PrimaryVLAN = input.NativeVLAN
		link.VLANIDs = append([]int{input.NativeVLAN}, allowedVLANs...)
	}
	return nil
}

// linkMediaRequest accepts only the physical cable media, never endpoint switchport settings.
type linkMediaRequest struct {
	CableType string `json:"cableType"`
}

// updateLinkMedia atomically changes one cable's media while preserving its endpoints and grouped links.
func (s *Server) updateLinkMedia(w http.ResponseWriter, request *http.Request) {
	var input linkMediaRequest
	if err := decodeJSON(w, request, &input); err != nil {
		writeDecodeError(w, err, "invalid link media")
		return
	}
	input.CableType = strings.TrimSpace(input.CableType)
	if input.CableType == "" || len(input.CableType) > 80 {
		writeError(w, http.StatusBadRequest, "cable type must contain 1 to 80 characters")
		return
	}
	id, linkID := request.PathValue("id"), request.PathValue("linkId")
	updated, err := s.mutate(request, id, func(topology *model.Topology) error {
		index := slices.IndexFunc(topology.Links, func(link model.Link) bool { return link.ID == linkID })
		if index < 0 {
			return store.ErrNotFound
		}
		topology.Links[index].CableType = input.CableType
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(id, "link_configured", updated)
	writeJSON(w, http.StatusOK, updated)
}

type linkDirectionRequest struct {
	SourcePortID string `json:"sourcePortId"`
}

func (s *Server) setLinkDirection(w http.ResponseWriter, request *http.Request) {
	var input linkDirectionRequest
	if err := decodeJSON(w, request, &input); err != nil {
		writeDecodeError(w, err, "invalid link direction")
		return
	}
	id := request.PathValue("id")
	linkID := request.PathValue("linkId")
	updated, err := s.mutate(request, id, func(topology *model.Topology) error {
		return applyLinkDirection(topology, linkID, input)
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(id, "link_direction_updated", updated)
	writeJSON(w, http.StatusOK, updated)
}

func applyLinkDirection(topology *model.Topology, linkID string, input linkDirectionRequest) error {
	linkIndex := slices.IndexFunc(topology.Links, func(link model.Link) bool { return link.ID == linkID })
	if linkIndex < 0 {
		return store.ErrNotFound
	}
	link := &topology.Links[linkIndex]
	if input.SourcePortID == link.SourcePortID {
		return nil
	}
	if input.SourcePortID != link.TargetPortID {
		return fmt.Errorf("%w: source port must be a current link endpoint", store.ErrInvalid)
	}

	link.SourceDeviceID, link.TargetDeviceID = link.TargetDeviceID, link.SourceDeviceID
	link.SourcePortID, link.TargetPortID = link.TargetPortID, link.SourcePortID
	link.SourceSide, link.TargetSide = link.TargetSide, link.SourceSide
	return nil
}

func (s *Server) deleteLink(w http.ResponseWriter, request *http.Request) {
	id := request.PathValue("id")
	linkID := request.PathValue("linkId")
	updated, err := s.mutate(request, id, func(topology *model.Topology) error {
		index := slices.IndexFunc(topology.Links, func(link model.Link) bool { return link.ID == linkID })
		if index < 0 {
			return store.ErrNotFound
		}
		removedLink := topology.Links[index]
		topology.Links = append(topology.Links[:index], topology.Links[index+1:]...)
		deactivateUnlinkedEndpointPorts(topology, removedLink)
		pruneLinkGroups(topology)
		pruneAttachedPlanReferences(topology)
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(id, "link_deleted", updated)
	writeJSON(w, http.StatusOK, updated)
}

func deactivateUnlinkedEndpointPorts(topology *model.Topology, removedLink model.Link) {
	unlinkedPortIDs := make(map[string]struct{}, 2)
	if removedLink.EffectiveSourceSide() == model.LinkEndpointSideFront {
		unlinkedPortIDs[removedLink.SourcePortID] = struct{}{}
	}
	if removedLink.EffectiveTargetSide() == model.LinkEndpointSideFront {
		unlinkedPortIDs[removedLink.TargetPortID] = struct{}{}
	}
	for _, link := range topology.Links {
		if link.EffectiveSourceSide() == model.LinkEndpointSideFront {
			delete(unlinkedPortIDs, link.SourcePortID)
		}
		if link.EffectiveTargetSide() == model.LinkEndpointSideFront {
			delete(unlinkedPortIDs, link.TargetPortID)
		}
	}
	if len(unlinkedPortIDs) == 0 {
		return
	}
	for deviceIndex := range topology.Devices {
		for portIndex := range topology.Devices[deviceIndex].Ports {
			port := &topology.Devices[deviceIndex].Ports[portIndex]
			if _, isUnlinked := unlinkedPortIDs[port.ID]; isUnlinked {
				port.Status = model.PortStatusDown
			}
		}
	}
}

func (s *Server) createLinkGroup(w http.ResponseWriter, request *http.Request) {
	var group model.LinkGroup
	if err := decodeJSON(w, request, &group); err != nil {
		writeDecodeError(w, err, "invalid link group")
		return
	}
	if group.ID == "" {
		var err error
		group.ID, err = model.NewID()
		if err != nil {
			s.fail(w, err)
			return
		}
	}
	id := request.PathValue("id")
	updated, err := s.mutate(request, id, func(topology *model.Topology) error {
		topology.LinkGroups = append(topology.LinkGroups, group)
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(id, "link_group_created", updated)
	writeJSON(w, http.StatusCreated, updated)
}

func (s *Server) updateLinkGroup(w http.ResponseWriter, request *http.Request) {
	var group model.LinkGroup
	if err := decodeJSON(w, request, &group); err != nil {
		writeDecodeError(w, err, "invalid link group")
		return
	}
	group.ID = request.PathValue("groupId")
	id := request.PathValue("id")
	updated, err := s.mutate(request, id, func(topology *model.Topology) error {
		index := slices.IndexFunc(topology.LinkGroups, func(current model.LinkGroup) bool { return current.ID == group.ID })
		if index < 0 {
			return store.ErrNotFound
		}
		topology.LinkGroups[index] = group
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(id, "link_group_updated", updated)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) deleteLinkGroup(w http.ResponseWriter, request *http.Request) {
	id := request.PathValue("id")
	groupID := request.PathValue("groupId")
	updated, err := s.mutate(request, id, func(topology *model.Topology) error {
		index := slices.IndexFunc(topology.LinkGroups, func(group model.LinkGroup) bool { return group.ID == groupID })
		if index < 0 {
			return store.ErrNotFound
		}
		topology.LinkGroups = append(topology.LinkGroups[:index], topology.LinkGroups[index+1:]...)
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(id, "link_group_deleted", updated)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) createSwitchSystem(w http.ResponseWriter, request *http.Request) {
	var system model.SwitchSystem
	if err := decodeJSON(w, request, &system); err != nil {
		writeDecodeError(w, err, "invalid switch system")
		return
	}
	if system.ID == "" {
		var err error
		system.ID, err = model.NewID()
		if err != nil {
			s.fail(w, err)
			return
		}
	}
	id := request.PathValue("id")
	updated, err := s.mutate(request, id, func(topology *model.Topology) error {
		topology.SwitchSystems = append(topology.SwitchSystems, system)
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(id, "switch_system_created", updated)
	writeJSON(w, http.StatusCreated, updated)
}

func (s *Server) updateSwitchSystem(w http.ResponseWriter, request *http.Request) {
	var system model.SwitchSystem
	if err := decodeJSON(w, request, &system); err != nil {
		writeDecodeError(w, err, "invalid switch system")
		return
	}
	system.ID = request.PathValue("systemId")
	id := request.PathValue("id")
	updated, err := s.mutate(request, id, func(topology *model.Topology) error {
		index := slices.IndexFunc(topology.SwitchSystems, func(current model.SwitchSystem) bool {
			return current.ID == system.ID
		})
		if index < 0 {
			return store.ErrNotFound
		}
		topology.SwitchSystems[index] = system
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(id, "switch_system_updated", updated)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) deleteSwitchSystem(w http.ResponseWriter, request *http.Request) {
	id := request.PathValue("id")
	systemID := request.PathValue("systemId")
	updated, err := s.mutate(request, id, func(topology *model.Topology) error {
		index := slices.IndexFunc(topology.SwitchSystems, func(system model.SwitchSystem) bool {
			return system.ID == systemID
		})
		if index < 0 {
			return store.ErrNotFound
		}
		topology.SwitchSystems = append(topology.SwitchSystems[:index], topology.SwitchSystems[index+1:]...)
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(id, "switch_system_deleted", updated)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) createFirewallCluster(w http.ResponseWriter, request *http.Request) {
	var cluster model.FirewallCluster
	if err := decodeJSON(w, request, &cluster); err != nil {
		writeDecodeError(w, err, "invalid firewall cluster")
		return
	}
	if cluster.ID == "" {
		var err error
		cluster.ID, err = model.NewID()
		if err != nil {
			s.fail(w, err)
			return
		}
	}
	id := request.PathValue("id")
	updated, err := s.mutate(request, id, func(topology *model.Topology) error {
		topology.FirewallClusters = append(topology.FirewallClusters, cluster)
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(id, "firewall_cluster_created", updated)
	writeJSON(w, http.StatusCreated, updated)
}

func (s *Server) updateFirewallCluster(w http.ResponseWriter, request *http.Request) {
	var cluster model.FirewallCluster
	if err := decodeJSON(w, request, &cluster); err != nil {
		writeDecodeError(w, err, "invalid firewall cluster")
		return
	}
	cluster.ID = request.PathValue("clusterId")
	id := request.PathValue("id")
	updated, err := s.mutate(request, id, func(topology *model.Topology) error {
		index := slices.IndexFunc(topology.FirewallClusters, func(current model.FirewallCluster) bool {
			return current.ID == cluster.ID
		})
		if index < 0 {
			return store.ErrNotFound
		}
		topology.FirewallClusters[index] = cluster
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(id, "firewall_cluster_updated", updated)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) deleteFirewallCluster(w http.ResponseWriter, request *http.Request) {
	id := request.PathValue("id")
	clusterID := request.PathValue("clusterId")
	updated, err := s.mutate(request, id, func(topology *model.Topology) error {
		index := slices.IndexFunc(topology.FirewallClusters, func(cluster model.FirewallCluster) bool {
			return cluster.ID == clusterID
		})
		if index < 0 {
			return store.ErrNotFound
		}
		topology.FirewallClusters = append(topology.FirewallClusters[:index], topology.FirewallClusters[index+1:]...)
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(id, "firewall_cluster_deleted", updated)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) listVLANs(w http.ResponseWriter, request *http.Request) {
	topology, err := s.getAuthorizedTopology(request, request.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, topology.VLANs)
}

func (s *Server) createVLAN(w http.ResponseWriter, request *http.Request) {
	var vlan model.VLAN
	if err := decodeJSON(w, request, &vlan); err != nil {
		writeDecodeError(w, err, "invalid vlan")
		return
	}
	id := request.PathValue("id")
	updated, err := s.mutate(request, id, func(topology *model.Topology) error {
		topology.VLANs = append(topology.VLANs, vlan)
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(id, "vlan_changed", updated)
	writeJSON(w, http.StatusCreated, updated)
}

func (s *Server) updateVLAN(w http.ResponseWriter, request *http.Request) {
	var vlan model.VLAN
	if err := decodeJSON(w, request, &vlan); err != nil {
		writeDecodeError(w, err, "invalid vlan")
		return
	}
	vlanID, err := strconv.Atoi(request.PathValue("vlanId"))
	if err != nil || vlan.ID != vlanID {
		writeError(w, http.StatusBadRequest, "vlan id does not match request path")
		return
	}
	id := request.PathValue("id")
	updated, err := s.mutate(request, id, func(topology *model.Topology) error {
		index := slices.IndexFunc(topology.VLANs, func(current model.VLAN) bool { return current.ID == vlanID })
		if index < 0 {
			return store.ErrNotFound
		}
		topology.VLANs[index] = vlan
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(id, "vlan_changed", updated)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) deleteVLAN(w http.ResponseWriter, request *http.Request) {
	vlanID, err := strconv.Atoi(request.PathValue("vlanId"))
	if err != nil || vlanID == 1 {
		writeError(w, http.StatusBadRequest, "vlan 1 cannot be deleted")
		return
	}
	id := request.PathValue("id")
	updated, err := s.mutate(request, id, func(topology *model.Topology) error {
		index := slices.IndexFunc(topology.VLANs, func(vlan model.VLAN) bool { return vlan.ID == vlanID })
		if index < 0 {
			return store.ErrNotFound
		}
		topology.VLANs = append(topology.VLANs[:index], topology.VLANs[index+1:]...)
		for deviceIndex := range topology.Devices {
			for portIndex := range topology.Devices[deviceIndex].Ports {
				port := &topology.Devices[deviceIndex].Ports[portIndex]
				if port.NativeVLAN == vlanID {
					port.NativeVLAN = 1
				}
				port.AllowedVLANs = slices.DeleteFunc(port.AllowedVLANs, func(value int) bool { return value == vlanID })
			}
		}
		for linkIndex := range topology.Links {
			link := &topology.Links[linkIndex]
			link.VLANIDs = slices.DeleteFunc(link.VLANIDs, func(value int) bool { return value == vlanID })
			if link.PrimaryVLAN == vlanID {
				link.PrimaryVLAN = 1
			}
		}
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(id, "vlan_changed", updated)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) analysis(w http.ResponseWriter, request *http.Request) {
	topology, err := s.getAuthorizedTopology(request, request.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	analysis, err := model.AnalyzeContext(request.Context(), topology)
	if err != nil {
		// The client went away or the timeout handler already answered.
		return
	}
	writeJSON(w, http.StatusOK, analysis)
}

func (s *Server) trace(w http.ResponseWriter, request *http.Request) {
	topology, err := s.getAuthorizedTopology(request, request.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	vlanID, err := strconv.Atoi(request.URL.Query().Get("vlan"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "vlan query parameter is required")
		return
	}
	links, err := model.TracePath(
		topology,
		request.URL.Query().Get("source"),
		request.URL.Query().Get("target"),
		vlanID,
	)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "no valid forwarding path")
		return
	}
	writeJSON(w, http.StatusOK, map[string][]string{"linkIds": links})
}

type createCommentThreadRequest struct {
	Anchor model.CommentAnchor `json:"anchor"`
	Author string              `json:"author"`
	Body   string              `json:"body"`
}

type createCommentReplyRequest struct {
	Author string `json:"author"`
	Body   string `json:"body"`
}

type updateCommentThreadRequest struct {
	Resolved bool `json:"resolved"`
}

func (s *Server) listCommentThreads(w http.ResponseWriter, request *http.Request) {
	topology, err := s.getAuthorizedTopology(request, request.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, topology.CommentThreads)
}

func (s *Server) createCommentThread(w http.ResponseWriter, request *http.Request) {
	var input createCommentThreadRequest
	if err := decodeJSON(w, request, &input); err != nil {
		writeDecodeError(w, err, "invalid comment thread")
		return
	}
	threadID, err := model.NewID()
	if err != nil {
		s.fail(w, err)
		return
	}
	messageID, err := model.NewID()
	if err != nil {
		s.fail(w, err)
		return
	}
	now := time.Now().UTC()
	thread := model.CommentThread{
		ID: threadID, Anchor: input.Anchor, CreatedAt: now, UpdatedAt: now,
		Messages: []model.CommentMessage{{
			ID: messageID, Author: s.commentAuthor(request, input.Author), Body: strings.TrimSpace(input.Body), CreatedAt: now, UpdatedAt: now,
		}},
	}
	topologyID := request.PathValue("id")
	updated, err := s.mutate(request, topologyID, func(topology *model.Topology) error {
		// A reused ID would make the survival check below find the older thread.
		if slices.ContainsFunc(topology.CommentThreads, func(existing model.CommentThread) bool { return existing.ID == thread.ID }) {
			return fmt.Errorf("%w: comment thread ID already exists", store.ErrInvalid)
		}
		topology.CommentThreads = append(topology.CommentThreads, thread)
		// mutate prunes detached threads; a new one must not vanish silently.
		pruneAttachedPlanReferences(topology)
		if !slices.ContainsFunc(topology.CommentThreads, func(kept model.CommentThread) bool { return kept.ID == thread.ID }) {
			return fmt.Errorf("%w: comment anchor does not exist", store.ErrInvalid)
		}
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(topologyID, "comment_created", updated)
	writeJSON(w, http.StatusCreated, updated)
}

func (s *Server) createCommentReply(w http.ResponseWriter, request *http.Request) {
	var input createCommentReplyRequest
	if err := decodeJSON(w, request, &input); err != nil {
		writeDecodeError(w, err, "invalid comment reply")
		return
	}
	messageID, err := model.NewID()
	if err != nil {
		s.fail(w, err)
		return
	}
	now := time.Now().UTC()
	message := model.CommentMessage{ID: messageID, Author: s.commentAuthor(request, input.Author), Body: strings.TrimSpace(input.Body), CreatedAt: now, UpdatedAt: now}
	topologyID := request.PathValue("id")
	threadID := request.PathValue("threadId")
	updated, err := s.mutate(request, topologyID, func(topology *model.Topology) error {
		for index := range topology.CommentThreads {
			if topology.CommentThreads[index].ID == threadID {
				topology.CommentThreads[index].Messages = append(topology.CommentThreads[index].Messages, message)
				topology.CommentThreads[index].UpdatedAt = now
				return nil
			}
		}
		return store.ErrNotFound
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(topologyID, "comment_replied", updated)
	writeJSON(w, http.StatusCreated, updated)
}

func (s *Server) updateCommentThread(w http.ResponseWriter, request *http.Request) {
	var input updateCommentThreadRequest
	if err := decodeJSON(w, request, &input); err != nil {
		writeDecodeError(w, err, "invalid comment thread update")
		return
	}
	topologyID := request.PathValue("id")
	threadID := request.PathValue("threadId")
	updated, err := s.mutate(request, topologyID, func(topology *model.Topology) error {
		for index := range topology.CommentThreads {
			if topology.CommentThreads[index].ID == threadID {
				topology.CommentThreads[index].Resolved = input.Resolved
				topology.CommentThreads[index].UpdatedAt = time.Now().UTC()
				return nil
			}
		}
		return store.ErrNotFound
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(topologyID, "comment_updated", updated)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) deleteCommentThread(w http.ResponseWriter, request *http.Request) {
	topologyID := request.PathValue("id")
	threadID := request.PathValue("threadId")
	updated, err := s.mutate(request, topologyID, func(topology *model.Topology) error {
		for index, thread := range topology.CommentThreads {
			if thread.ID == threadID {
				topology.CommentThreads = slices.Delete(topology.CommentThreads, index, index+1)
				return nil
			}
		}
		return store.ErrNotFound
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(topologyID, "comment_deleted", updated)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) listDocumentationLinks(w http.ResponseWriter, request *http.Request) {
	topology, err := s.getAuthorizedTopology(request, request.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, topology.DocumentationLinks)
}

func (s *Server) createDocumentationLink(w http.ResponseWriter, request *http.Request) {
	var documentationLink model.DocumentationLink
	if err := decodeJSON(w, request, &documentationLink); err != nil {
		writeDecodeError(w, err, "invalid documentation link")
		return
	}
	if documentationLink.ID == "" {
		id, err := model.NewID()
		if err != nil {
			s.fail(w, err)
			return
		}
		documentationLink.ID = id
	}
	documentationLink.Label = strings.TrimSpace(documentationLink.Label)
	documentationLink.URL = strings.TrimSpace(documentationLink.URL)
	documentationLink.CreatedAt = time.Now().UTC()
	topologyID := request.PathValue("id")
	updated, err := s.mutate(request, topologyID, func(topology *model.Topology) error {
		// A reused ID would make the survival check below find the older link.
		if slices.ContainsFunc(topology.DocumentationLinks, func(existing model.DocumentationLink) bool { return existing.ID == documentationLink.ID }) {
			return fmt.Errorf("%w: documentation link ID already exists", store.ErrInvalid)
		}
		topology.DocumentationLinks = append(topology.DocumentationLinks, documentationLink)
		// mutate prunes detached links; a new one must not vanish silently.
		pruneAttachedPlanReferences(topology)
		if !slices.ContainsFunc(topology.DocumentationLinks, func(kept model.DocumentationLink) bool { return kept.ID == documentationLink.ID }) {
			return fmt.Errorf("%w: documentation link target does not exist", store.ErrInvalid)
		}
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(topologyID, "documentation_link_created", updated)
	writeJSON(w, http.StatusCreated, updated)
}

func (s *Server) deleteDocumentationLink(w http.ResponseWriter, request *http.Request) {
	topologyID := request.PathValue("id")
	documentationLinkID := request.PathValue("linkId")
	updated, err := s.mutate(request, topologyID, func(topology *model.Topology) error {
		for index, documentationLink := range topology.DocumentationLinks {
			if documentationLink.ID == documentationLinkID {
				topology.DocumentationLinks = slices.Delete(topology.DocumentationLinks, index, index+1)
				return nil
			}
		}
		return store.ErrNotFound
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(topologyID, "documentation_link_deleted", updated)
	writeJSON(w, http.StatusOK, updated)
}

type createShareGrantRequest struct {
	Name      string     `json:"name"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
}

type shareGrantResponse struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Revision  uint64     `json:"revision,omitempty"`
	Path      string     `json:"path,omitempty"`
	Token     string     `json:"token,omitempty"`
	CreatedAt time.Time  `json:"createdAt"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
}

func (s *Server) listShareGrants(w http.ResponseWriter, request *http.Request) {
	topology, err := s.getAuthorizedTopology(request, request.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	shares := make([]shareGrantResponse, 0, len(topology.ShareGrants))
	for _, share := range topology.ShareGrants {
		expiresAt := shareExpiry(share)
		shares = append(shares, shareGrantResponse{ID: share.ID, Name: share.Name, CreatedAt: share.CreatedAt, ExpiresAt: &expiresAt})
	}
	writeJSON(w, http.StatusOK, shares)
}

var errShareLinksOff = errors.New("share links are not served for this organization")

func (s *Server) createShareGrant(w http.ResponseWriter, request *http.Request) {
	var input createShareGrantRequest
	if err := decodeJSON(w, request, &input); err != nil {
		writeDecodeError(w, err, "invalid share settings")
		return
	}
	shareID, err := model.NewID()
	if err != nil {
		s.fail(w, err)
		return
	}
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		s.fail(w, fmt.Errorf("generating share token: %w", err))
		return
	}
	token := base64.RawURLEncoding.EncodeToString(tokenBytes)
	digest := sha256.Sum256([]byte(token))
	now := time.Now().UTC()
	expiresAt := now.Add(defaultShareLifetime)
	if input.ExpiresAt != nil {
		expiresAt = input.ExpiresAt.UTC()
	}
	if !expiresAt.After(now) || expiresAt.After(now.Add(maxShareLifetime)) {
		writeError(w, http.StatusBadRequest, "share expiry must be in the future and at most 365 days away")
		return
	}
	grant := model.ShareGrant{
		ID: shareID, Name: strings.TrimSpace(input.Name), TokenHash: hex.EncodeToString(digest[:]), CreatedAt: now, ExpiresAt: &expiresAt,
	}
	if grant.Name == "" {
		grant.Name = "Read-only share"
	}
	topologyID := request.PathValue("id")
	updated, err := s.mutate(request, topologyID, func(topology *model.Topology) error {
		// A link that would never be served must not be handed out.
		if s.auth != nil && !s.auth.ShareLinksServed(topology.OrganizationID) {
			return errShareLinksOff
		}
		topology.ShareGrants = append(topology.ShareGrants, grant)
		return nil
	})
	if errors.Is(err, errShareLinksOff) {
		writeError(w, http.StatusConflict, "share links are unavailable for the Guest workspace while Guest access is disabled")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(topologyID, "share_created", updated)
	s.logger.Info("share link created", "event", "share_created", "user_id", principalFromRequest(request).UserID,
		"topology_id", topologyID, "share_id", grant.ID, "expires_at", expiresAt)
	writeJSON(w, http.StatusCreated, shareGrantResponse{
		ID: grant.ID, Name: grant.Name, Token: token,
		Path:      "/api/v1/shared/" + topologyID + "/" + token,
		Revision:  updated.Revision,
		CreatedAt: grant.CreatedAt, ExpiresAt: grant.ExpiresAt,
	})
}

func (s *Server) deleteShareGrant(w http.ResponseWriter, request *http.Request) {
	topologyID := request.PathValue("id")
	shareID := request.PathValue("shareId")
	updated, err := s.mutate(request, topologyID, func(topology *model.Topology) error {
		for index, share := range topology.ShareGrants {
			if share.ID == shareID {
				topology.ShareGrants = slices.Delete(topology.ShareGrants, index, index+1)
				return nil
			}
		}
		return store.ErrNotFound
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.publish(topologyID, "share_deleted", updated)
	s.logger.Info("share link revoked", "event", "share_deleted", "user_id", principalFromRequest(request).UserID,
		"topology_id", topologyID, "share_id", shareID)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) getSharedTopology(w http.ResponseWriter, request *http.Request) {
	token := request.PathValue("token")
	decoded, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(decoded) != 32 {
		writeError(w, http.StatusNotFound, "share link not found")
		return
	}
	topology, err := s.store.Get(request.Context(), request.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "share link not found")
		return
	}
	// Guests may mint links, so a link into the Guest workspace must not keep
	// publishing a map after Guest access is switched off.
	if s.auth != nil && !s.auth.ShareLinksServed(topology.OrganizationID) {
		writeError(w, http.StatusNotFound, "share link not found")
		return
	}
	digest := sha256.Sum256([]byte(token))
	now := time.Now().UTC()
	granted := false
	for _, share := range topology.ShareGrants {
		expected, decodeErr := hex.DecodeString(share.TokenHash)
		matches := decodeErr == nil && len(expected) == len(digest) && subtle.ConstantTimeCompare(expected, digest[:]) == 1
		if matches && shareExpiry(share).After(now) {
			granted = true
		}
	}
	if !granted {
		writeError(w, http.StatusNotFound, "share link not found")
		return
	}
	topology.ShareGrants = []model.ShareGrant{}
	// Comment threads carry account names and internal discussion; an
	// anonymous link holder gets the map, not the conversation about it.
	topology.CommentThreads = []model.CommentThread{}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	writeJSON(w, http.StatusOK, topology)
}

func (s *Server) events(w http.ResponseWriter, request *http.Request) {
	// With auth on, protected has authorized the stream and reported any
	// lookup error; without it, nothing else proves the topology exists.
	topologyID := request.PathValue("id")
	if s.auth == nil {
		if _, err := s.store.TopologyOrganizationID(request.Context(), topologyID); err != nil {
			s.fail(w, err)
			return
		}
	}
	release, acquired := s.acquireSessionStream(request)
	if !acquired {
		writeError(w, http.StatusTooManyRequests, "too many open event streams")
		return
	}
	defer release()
	events, cancel, err := s.broker.TrySubscribe(topologyID)
	defer cancel()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "event stream capacity reached")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	controller := http.NewResponseController(w)
	// The server sets no WriteTimeout, so a deadline left behind would fail
	// the next response on a reused connection.
	defer func() { _ = controller.SetWriteDeadline(time.Time{}) }()
	// Not every ResponseWriter supports deadlines; the stream still works without.
	_ = controller.SetWriteDeadline(time.Now().Add(eventWriteTimeout))
	if _, err := fmt.Fprint(w, ": connected\n\n"); err != nil {
		return
	}
	if err := controller.Flush(); err != nil {
		return
	}
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	// gone tells the client its map was deleted, so it stops reconnecting.
	gone := func() {
		if _, err := s.store.TopologyOrganizationID(request.Context(), topologyID); errors.Is(err, store.ErrNotFound) {
			_, _ = fmt.Fprint(w, "event: topology_deleted\ndata: {}\n\n")
			_ = controller.Flush()
		}
	}
	for {
		select {
		case <-request.Context().Done():
			return
		case event, open := <-events:
			if !open {
				return
			}
			_ = controller.SetWriteDeadline(time.Now().Add(eventWriteTimeout))
			// The owning organization is re-read for every event: a map can move
			// between organizations without the event saying so.
			organizationID, authorized := s.eventStreamAuthorized(request, topologyID)
			if !authorized {
				gone()
				return
			}
			if event.OrganizationID != "" && event.OrganizationID != organizationID {
				// Produced while the topology belonged to another organization.
				continue
			}
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.Type, event.Data); err != nil {
				return
			}
		case <-heartbeat.C:
			_ = controller.SetWriteDeadline(time.Now().Add(eventWriteTimeout))
			if _, authorized := s.eventStreamAuthorized(request, topologyID); !authorized {
				gone()
				return
			}
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
		}
		if err := controller.Flush(); err != nil {
			return
		}
	}
}

// commentAuthor attributes a comment to the signed-in account. The free-text
// author is used only when the server runs without authentication.
func (s *Server) commentAuthor(request *http.Request, provided string) string {
	session, authenticated := s.sessionFromRequest(request)
	if !authenticated {
		return strings.TrimSpace(provided)
	}
	if session.Principal.IsGuest() {
		return "Guest"
	}
	return session.Principal.Username
}

// acquireSessionStream reserves one of the session's event-stream slots. Without
// authentication there is no session to account against.
func (s *Server) acquireSessionStream(request *http.Request) (func(), bool) {
	session, authenticated := s.sessionFromRequest(request)
	if !authenticated {
		return func() {}, true
	}
	s.streamMu.Lock()
	defer s.streamMu.Unlock()
	if s.sessionStreams == nil {
		s.sessionStreams = make(map[string]int)
	}
	limit := maxSessionEventStreams
	if session.Principal.IsGuest() {
		limit = maxGuestEventStreams
	}
	if s.sessionStreams[session.Token] >= limit {
		return nil, false
	}
	s.sessionStreams[session.Token]++
	var once sync.Once
	return func() {
		once.Do(func() {
			s.streamMu.Lock()
			defer s.streamMu.Unlock()
			if s.sessionStreams[session.Token]--; s.sessionStreams[session.Token] <= 0 {
				delete(s.sessionStreams, session.Token)
			}
		})
	}, true
}

// eventStreamAuthorized re-checks an open stream on every event and heartbeat.
// It reads only the owning organization so idle streams never reload, decode
// and validate the full document.
func (s *Server) eventStreamAuthorized(request *http.Request, topologyID string) (string, bool) {
	organizationID, err := s.store.TopologyOrganizationID(request.Context(), topologyID)
	if err != nil {
		return "", false
	}
	return organizationID, s.sessionMayAccess(request, topologyID, organizationID)
}

// sessionMayAccess checks the request's live session against a known owning
// organization without touching the store.
func (s *Server) sessionMayAccess(request *http.Request, topologyID, organizationID string) bool {
	if s.auth == nil {
		return true
	}
	session, authenticated := s.sessionFromRequest(request)
	return authenticated && s.auth.CanAccessTopology(session.Principal, topologyID, organizationID)
}

func (s *Server) staticFile(w http.ResponseWriter, request *http.Request) {
	requested := strings.TrimPrefix(path.Clean("/"+request.PathValue("path")), "/")
	if requested == "." || requested == "" {
		requested = "index.html"
	}
	if s.auth != nil && (requested == "index.html" || path.Ext(requested) == "") {
		if _, authenticated := s.sessionFromRequest(request); !authenticated {
			http.Redirect(w, request, "/login", http.StatusSeeOther)
			return
		}
	}
	data, err := fs.ReadFile(s.static, requested)
	if err != nil {
		requested = "index.html"
		if s.auth != nil {
			if _, authenticated := s.sessionFromRequest(request); !authenticated {
				http.Redirect(w, request, "/login", http.StatusSeeOther)
				return
			}
		}
		data, err = fs.ReadFile(s.static, requested)
	}
	if err != nil {
		writeError(w, http.StatusNotFound, "asset not found")
		return
	}
	s.serveStaticContent(w, request, requested, data)
}

func (s *Server) serveStaticAsset(w http.ResponseWriter, request *http.Request, requested string) {
	data, err := fs.ReadFile(s.static, requested)
	if err != nil {
		writeError(w, http.StatusNotFound, "asset not found")
		return
	}
	s.serveStaticContent(w, request, requested, data)
}

func (s *Server) serveStaticContent(w http.ResponseWriter, request *http.Request, requested string, data []byte) {
	contentType := mime.TypeByExtension(path.Ext(requested))
	if contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	w.Header().Set("Cache-Control", "no-cache")
	etag, ok := s.staticETags.Load(requested)
	if !ok {
		sum := sha256.Sum256(data)
		etag, _ = s.staticETags.LoadOrStore(requested, `"`+hex.EncodeToString(sum[:])+`"`)
	}
	w.Header().Set("ETag", etag.(string))
	http.ServeContent(w, request, requested, time.Time{}, bytes.NewReader(data))
}

func (s *Server) publish(id, eventType string, topology model.Topology) {
	if err := s.broker.PublishScoped(id, topology.OrganizationID, eventType, publicTopology(topology)); err != nil {
		s.logger.Error("publishing sse event", "event", eventType, "error", err)
	}
}

func (s *Server) mutate(request *http.Request, id string, mutation func(*model.Topology) error) (model.Topology, error) {
	expectedRevision, err := parseExpectedRevision(request.Header.Get("If-Match"))
	if err != nil {
		return model.Topology{}, fmt.Errorf("%w: %w", store.ErrInvalid, err)
	}
	var previousPhotos []model.Photo
	// Detached photo files are removed after the commit and outside the
	// process-wide lock, so slow storage never delays other organizations.
	updated, err := func() (model.Topology, error) {
		s.directoryMu.RLock()
		defer s.directoryMu.RUnlock()
		return s.store.MutateAtRevision(request.Context(), id, expectedRevision, func(topology *model.Topology) error {
			if !s.authorizedTopologySnapshot(request, *topology) {
				return store.ErrNotFound
			}
			previousPhotos = slices.Clone(topology.Photos)
			if err := mutation(topology); err != nil {
				return err
			}
			pruneAttachedPlanReferences(topology)
			return nil
		})
	}()
	if err != nil {
		return model.Topology{}, err
	}
	if s.media != nil {
		for _, photo := range removedPhotos(previousPhotos, updated.Photos) {
			if err := s.media.Remove(id, photo.ID, photo.MediaType); err != nil {
				s.logger.Error("removing detached photo", "topology_id", id, "photo_id", photo.ID, "error", err)
			}
		}
	}
	return updated, nil
}

func (s *Server) authorizedTopologySnapshot(request *http.Request, topology model.Topology) bool {
	return s.sessionMayAccess(request, topology.ID, topology.OrganizationID)
}

func removedPhotos(before, after []model.Photo) []model.Photo {
	remaining := make(map[string]struct{}, len(after))
	for _, photo := range after {
		remaining[photo.ID] = struct{}{}
	}
	return slices.DeleteFunc(slices.Clone(before), func(photo model.Photo) bool {
		_, exists := remaining[photo.ID]
		return exists
	})
}

func parseExpectedRevision(value string) (uint64, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, nil
	}
	value = strings.TrimPrefix(value, "W/")
	value = strings.Trim(value, "\"")
	value = strings.TrimPrefix(value, "rev-")
	revision, err := strconv.ParseUint(value, 10, 64)
	if err != nil || revision == 0 {
		return 0, errors.New("If-Match must contain a positive topology revision")
	}
	return revision, nil
}

func topologyRevisionETag(revision uint64) string {
	return fmt.Sprintf("\"rev-%d\"", revision)
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	message := "internal server error"
	switch {
	case errors.Is(err, store.ErrNotFound):
		status = http.StatusNotFound
		message = "resource not found"
	case errors.Is(err, store.ErrConflict):
		status = http.StatusConflict
		message = "resource already exists"
	case errors.Is(err, store.ErrInvalid):
		status = http.StatusBadRequest
		message = "request violates topology rules"
		// An MCP client is a model that can only correct itself if it sees which rule.
		if _, mcp := w.(*mcpRecorder); mcp {
			message = err.Error()
		}
	}
	var revisionConflict *store.RevisionConflictError
	if errors.As(err, &revisionConflict) {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":            "topology changed since it was loaded",
			"expectedRevision": revisionConflict.Expected,
			"currentRevision":  revisionConflict.Actual,
		})
		return
	}
	if status >= 500 {
		s.logger.Error("http handler error", "error", err)
	}
	writeError(w, status, message)
}

func newBlankTopology(name string) (model.Topology, error) {
	id, err := model.NewID()
	if err != nil {
		return model.Topology{}, err
	}
	if strings.TrimSpace(name) == "" {
		name = "Untitled topology"
	}
	now := time.Now().UTC()
	return model.Topology{
		ID:               id,
		Name:             strings.TrimSpace(name),
		OrganizationID:   model.DefaultOrganizationID,
		Organization:     model.DefaultOrganizationName,
		Racks:            []model.Rack{},
		Devices:          []model.Device{},
		Links:            []model.Link{},
		LinkGroups:       []model.LinkGroup{},
		SwitchSystems:    []model.SwitchSystem{},
		FirewallClusters: []model.FirewallCluster{},
		VLANs:            []model.VLAN{{ID: 1, Name: "Native", ColorHex: "#8a9ba8", Description: "Default untagged network"}},
		CreatedAt:        now,
		UpdatedAt:        now,
	}, nil
}

func pruneLinkGroups(topology *model.Topology) {
	linkIDs := make(map[string]struct{}, len(topology.Links))
	for _, link := range topology.Links {
		linkIDs[link.ID] = struct{}{}
	}
	groups := topology.LinkGroups[:0]
	for _, group := range topology.LinkGroups {
		members := group.LinkIDs[:0]
		for _, linkID := range group.LinkIDs {
			if _, exists := linkIDs[linkID]; exists {
				members = append(members, linkID)
			}
		}
		group.LinkIDs = members
		if len(group.LinkIDs) >= 2 {
			if group.Mode == model.LinkGroupModeFailover && !slices.Contains(group.LinkIDs, group.PrimaryLinkID) {
				group.PrimaryLinkID = group.LinkIDs[0]
			}
			groups = append(groups, group)
		}
	}
	topology.LinkGroups = groups
}

func pruneSwitchSystems(topology *model.Topology) {
	deviceIDs := make(map[string]struct{}, len(topology.Devices))
	for _, device := range topology.Devices {
		deviceIDs[device.ID] = struct{}{}
	}
	systems := topology.SwitchSystems[:0]
	for _, system := range topology.SwitchSystems {
		members := system.DeviceIDs[:0]
		for _, deviceID := range system.DeviceIDs {
			if _, exists := deviceIDs[deviceID]; exists {
				members = append(members, deviceID)
			}
		}
		system.DeviceIDs = members
		if len(system.DeviceIDs) >= 2 {
			systems = append(systems, system)
		}
	}
	topology.SwitchSystems = systems
}

func pruneFirewallClusters(topology *model.Topology) {
	deviceIDs := make(map[string]struct{}, len(topology.Devices))
	for _, device := range topology.Devices {
		deviceIDs[device.ID] = struct{}{}
	}
	clusters := topology.FirewallClusters[:0]
	for _, cluster := range topology.FirewallClusters {
		members := cluster.DeviceIDs[:0]
		for _, deviceID := range cluster.DeviceIDs {
			if _, exists := deviceIDs[deviceID]; exists {
				members = append(members, deviceID)
			}
		}
		cluster.DeviceIDs = members
		if len(cluster.DeviceIDs) < 2 {
			continue
		}
		if cluster.Mode == model.FirewallClusterModeActivePassive && !slices.Contains(cluster.DeviceIDs, cluster.ActiveDeviceID) {
			cluster.ActiveDeviceID = cluster.DeviceIDs[0]
		}
		clusters = append(clusters, cluster)
	}
	topology.FirewallClusters = clusters
}

func pruneAttachedPlanReferences(topology *model.Topology) {
	racks := make(map[string]struct{}, len(topology.Racks))
	devices := make(map[string]struct{}, len(topology.Devices))
	ports := make(map[string]struct{})
	links := make(map[string]struct{}, len(topology.Links))
	annotations := make(map[string]struct{}, len(topology.Annotations))
	for _, rack := range topology.Racks {
		racks[rack.ID] = struct{}{}
	}
	for _, device := range topology.Devices {
		devices[device.ID] = struct{}{}
		for _, port := range device.Ports {
			ports[port.ID] = struct{}{}
		}
	}
	for _, link := range topology.Links {
		links[link.ID] = struct{}{}
	}
	for _, annotation := range topology.Annotations {
		annotations[annotation.ID] = struct{}{}
	}
	threads := topology.CommentThreads[:0]
	for _, thread := range topology.CommentThreads {
		keep := thread.Anchor.Kind == model.CommentAnchorCanvas
		if thread.Anchor.Kind == model.CommentAnchorDevice {
			_, keep = devices[thread.Anchor.TargetID]
		}
		if thread.Anchor.Kind == model.CommentAnchorPort {
			_, keep = ports[thread.Anchor.TargetID]
		}
		if thread.Anchor.Kind == model.CommentAnchorLink {
			_, keep = links[thread.Anchor.TargetID]
		}
		if keep {
			threads = append(threads, thread)
		}
	}
	topology.CommentThreads = threads
	documentationLinks := topology.DocumentationLinks[:0]
	for _, documentationLink := range topology.DocumentationLinks {
		keep := documentationLink.TargetKind == model.DocumentationTargetTopology && documentationLink.TargetID == topology.ID
		switch documentationLink.TargetKind {
		case model.DocumentationTargetRack:
			_, keep = racks[documentationLink.TargetID]
		case model.DocumentationTargetDevice:
			_, keep = devices[documentationLink.TargetID]
		case model.DocumentationTargetPort:
			_, keep = ports[documentationLink.TargetID]
		case model.DocumentationTargetLink:
			_, keep = links[documentationLink.TargetID]
		}
		if keep {
			documentationLinks = append(documentationLinks, documentationLink)
		}
	}
	topology.DocumentationLinks = documentationLinks
	photos := topology.Photos[:0]
	for _, photo := range topology.Photos {
		keep := photo.TargetKind == model.PhotoTargetTopology && photo.TargetID == topology.ID
		switch photo.TargetKind {
		case model.PhotoTargetRack:
			_, keep = racks[photo.TargetID]
		case model.PhotoTargetDevice:
			_, keep = devices[photo.TargetID]
		case model.PhotoTargetPort:
			_, keep = ports[photo.TargetID]
		case model.PhotoTargetLink:
			_, keep = links[photo.TargetID]
		case model.PhotoTargetAnnotation:
			_, keep = annotations[photo.TargetID]
		}
		if keep {
			photos = append(photos, photo)
		}
	}
	topology.Photos = photos
}

func mountedDevicePosition(rack model.Rack, device model.Device) (float64, float64) {
	const (
		rackDeviceInset  = 30
		rackHeaderHeight = 64
		rackUnitHeight   = 100
	)
	x := rack.PositionX + rackDeviceInset
	topUnit := device.RackUnit + device.Faceplate.UnitsU - 1
	y := rack.PositionY + rackHeaderHeight + float64(rack.HeightU-topUnit)*rackUnitHeight
	return x, y
}

// ensureDeviceIDs fills missing endpoint IDs without renumbering existing physical sockets.
func ensureDeviceIDs(device *model.Device) error {
	if device.ID == "" {
		id, err := model.NewID()
		if err != nil {
			return err
		}
		device.ID = id
	}
	for index := range device.Ports {
		if device.Ports[index].ID == "" {
			id, err := model.NewID()
			if err != nil {
				return err
			}
			device.Ports[index].ID = id
		}
		device.Ports[index].DeviceID = device.ID
	}
	device.NormalizePortIndices()
	return nil
}
