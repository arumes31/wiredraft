package handler

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"wiredraft/internal/auth"
	"wiredraft/internal/model"
)

// mcpTokenKey carries the caller's API token into the REST handlers a tool
// runs. They resolve it again on every access check, so an account disabled
// or regranted mid-request is refused like a revoked browser session.
type mcpTokenKey struct{}

// mcpProtocolVersions lists the Model Context Protocol revisions served. The
// endpoint is stateless, so the handshake of the older revisions and the
// per-request metadata of 2026-07-28 are answered by the same code.
var mcpProtocolVersions = []string{"2026-07-28", "2025-11-25", "2025-06-18", "2025-03-26"}

const mcpInstructions = `WireDraft documents physical networks: racks, devices with ports, cables (links), VLANs and groups, stored as one map (topology) per site.
Read: list_topologies, then get_topology for the whole map. Draw: create_rack, create_device (ports are part of the device), create_link or create_links.
Every change returns the map's new revision and the objects it touched (the whole map where a change spreads to other objects); pass fullResult=true for the whole map. Pass the last revision you saw as "revision" to detect edits by other people (409 means reload and retry). Rooms and annotations have no tool of their own: change them with replace_topology.
IDs may be omitted when creating objects; the server assigns them. Ports are addressed by their port ID.`

// mcpTool maps one MCP tool onto one REST route, so tools reuse the route's
// validation, authorization, revision check and live-update publishing.
type mcpTool struct {
	name, description string
	method, path      string
	body              reflect.Type // JSON body the route decodes, nil for none
	query             []string     // query parameters
	collection        string       // topology key whose touched elements are returned
	spreads           bool         // changes objects beyond the addressed one, so the whole map is returned
}

func bodyOf[T any]() reflect.Type { return reflect.TypeFor[T]() }

const mcpTopology = "/api/v1/topologies/{id}"

var mcpTools = []mcpTool{
	{name: "get_account", description: "Show the account this token acts as and the organizations it may use."},
	{name: "list_topologies", description: "List the maps this account can open, with their counts.", method: "GET", path: "/api/v1/topologies"},
	{name: "create_topology", description: "Create a map in an organization. Template may be empty or \"demo\".", method: "POST", path: "/api/v1/topologies", body: bodyOf[createTopologyRequest]()},
	{name: "get_topology", description: "Read a whole map: racks, devices, ports, cables, VLANs, groups, comments.", method: "GET", path: mcpTopology},
	{name: "replace_topology", description: "Replace a whole map document. Requires revision. Photos and comments are kept as stored on the server.", method: "PUT", path: mcpTopology, body: bodyOf[model.Topology]()},
	{name: "delete_topology", description: "Delete a map with its photos for good.", method: "DELETE", path: mcpTopology},
	{name: "duplicate_topology", description: "Copy a map under a new name.", method: "POST", path: mcpTopology + "/duplicate", body: bodyOf[struct {
		Name string `json:"name"`
	}]()},
	{name: "create_rack", description: "Add a rack.", method: "POST", path: mcpTopology + "/racks", body: bodyOf[model.Rack](), collection: "racks"},
	{name: "update_rack", description: "Replace a rack's fields.", method: "PUT", path: mcpTopology + "/racks/{rackId}", body: bodyOf[model.Rack](), collection: "racks"},
	{name: "delete_rack", description: "Delete a rack; its devices are released, not deleted.", method: "DELETE", path: mcpTopology + "/racks/{rackId}"},
	{name: "create_device", description: "Add a device with its ports, optionally mounted in a rack (rackId, rackUnit).", method: "POST", path: mcpTopology + "/devices", body: bodyOf[model.Device](), collection: "devices"},
	{name: "update_device", description: "Replace a device, including its port list.", method: "PUT", path: mcpTopology + "/devices/{deviceId}", body: bodyOf[model.Device](), collection: "devices"},
	{name: "delete_device", description: "Delete a device and the cables attached to it.", method: "DELETE", path: mcpTopology + "/devices/{deviceId}"},
	{name: "update_port", description: "Replace one port's configuration (mode, VLANs, speed, label).", method: "PUT", path: mcpTopology + "/ports/{portId}", body: bodyOf[model.Port](), spreads: true},
	{name: "create_link", description: "Connect two ports with a cable.", method: "POST", path: mcpTopology + "/links", body: bodyOf[model.Link](), collection: "links"},
	{name: "create_links", description: "Connect up to 96 port pairs in one change.", method: "POST", path: mcpTopology + "/links/bulk", body: bodyOf[createLinksRequest](), collection: "links"},
	{name: "configure_link", description: "Set a cable's switching configuration on both ends.", method: "PUT", path: mcpTopology + "/links/{linkId}/configuration", body: bodyOf[linkConfigurationRequest](), spreads: true},
	{name: "update_link_media", description: "Set a cable's type and physical details.", method: "PUT", path: mcpTopology + "/links/{linkId}/media", body: bodyOf[linkMediaRequest](), collection: "links"},
	{name: "set_link_direction", description: "Choose which end of a cable is the source.", method: "PUT", path: mcpTopology + "/links/{linkId}/direction", body: bodyOf[linkDirectionRequest](), collection: "links"},
	{name: "repatch_link", description: "Move one end of a cable to another port.", method: "PUT", path: mcpTopology + "/links/{linkId}/endpoint", body: bodyOf[linkRepatchRequest](), spreads: true},
	{name: "delete_link", description: "Remove a cable.", method: "DELETE", path: mcpTopology + "/links/{linkId}"},
	{name: "create_link_group", description: "Bundle cables into a LAG, MC-LAG or failover group.", method: "POST", path: mcpTopology + "/link-groups", body: bodyOf[model.LinkGroup](), collection: "linkGroups"},
	{name: "update_link_group", description: "Replace a cable group.", method: "PUT", path: mcpTopology + "/link-groups/{groupId}", body: bodyOf[model.LinkGroup](), collection: "linkGroups"},
	{name: "delete_link_group", description: "Remove a cable group; the cables stay.", method: "DELETE", path: mcpTopology + "/link-groups/{groupId}"},
	{name: "create_switch_system", description: "Combine switches into a stack or chassis system.", method: "POST", path: mcpTopology + "/switch-systems", body: bodyOf[model.SwitchSystem](), collection: "switchSystems"},
	{name: "update_switch_system", description: "Replace a switch system.", method: "PUT", path: mcpTopology + "/switch-systems/{systemId}", body: bodyOf[model.SwitchSystem](), collection: "switchSystems"},
	{name: "delete_switch_system", description: "Remove a switch system; the switches stay.", method: "DELETE", path: mcpTopology + "/switch-systems/{systemId}"},
	{name: "create_firewall_cluster", description: "Combine firewalls into a high-availability cluster.", method: "POST", path: mcpTopology + "/firewall-clusters", body: bodyOf[model.FirewallCluster](), collection: "firewallClusters"},
	{name: "update_firewall_cluster", description: "Replace a firewall cluster.", method: "PUT", path: mcpTopology + "/firewall-clusters/{clusterId}", body: bodyOf[model.FirewallCluster](), collection: "firewallClusters"},
	{name: "delete_firewall_cluster", description: "Remove a firewall cluster; the firewalls stay.", method: "DELETE", path: mcpTopology + "/firewall-clusters/{clusterId}"},
	{name: "list_vlans", description: "List a map's VLANs.", method: "GET", path: mcpTopology + "/vlans"},
	{name: "create_vlan", description: "Add a VLAN.", method: "POST", path: mcpTopology + "/vlans", body: bodyOf[model.VLAN](), collection: "vlans"},
	{name: "update_vlan", description: "Replace a VLAN. vlanId is the numeric VLAN ID.", method: "PUT", path: mcpTopology + "/vlans/{vlanId}", body: bodyOf[model.VLAN](), collection: "vlans"},
	{name: "delete_vlan", description: "Delete a VLAN by its numeric ID.", method: "DELETE", path: mcpTopology + "/vlans/{vlanId}"},
	{name: "analyze_topology", description: "Check a map for loops, VLAN mismatches, spanning-tree state and other findings.", method: "GET", path: mcpTopology + "/analysis"},
	{name: "trace_path", description: "Find the cables a VLAN's traffic takes between two ports (source and target are port IDs).", method: "GET", path: mcpTopology + "/trace", query: []string{"source", "target", "vlan"}},
	{name: "list_comments", description: "List a map's comment threads.", method: "GET", path: mcpTopology + "/comments"},
	{name: "create_comment", description: "Start a comment thread on the map or one of its objects.", method: "POST", path: mcpTopology + "/comments", body: bodyOf[createCommentThreadRequest](), collection: "commentThreads"},
	{name: "reply_to_comment", description: "Reply in a comment thread.", method: "POST", path: mcpTopology + "/comments/{threadId}/replies", body: bodyOf[createCommentReplyRequest](), collection: "commentThreads"},
	{name: "update_comment", description: "Resolve or reopen a comment thread.", method: "PUT", path: mcpTopology + "/comments/{threadId}", body: bodyOf[updateCommentThreadRequest](), collection: "commentThreads"},
	{name: "delete_comment", description: "Delete a comment thread.", method: "DELETE", path: mcpTopology + "/comments/{threadId}"},
	{name: "list_documentation_links", description: "List the documentation links attached to a map.", method: "GET", path: mcpTopology + "/documentation-links"},
	{name: "create_documentation_link", description: "Attach an HTTP(S) documentation link to the map or one of its objects.", method: "POST", path: mcpTopology + "/documentation-links", body: bodyOf[model.DocumentationLink](), collection: "documentationLinks"},
	{name: "delete_documentation_link", description: "Remove a documentation link.", method: "DELETE", path: mcpTopology + "/documentation-links/{linkId}"},
	{name: "list_shares", description: "List a map's read-only share links.", method: "GET", path: mcpTopology + "/shares"},
	{name: "create_share", description: "Create a read-only share link. Its path is shown once.", method: "POST", path: mcpTopology + "/shares", body: bodyOf[createShareGrantRequest]()},
	{name: "delete_share", description: "Revoke a read-only share link.", method: "DELETE", path: mcpTopology + "/shares/{shareId}"},
	{name: "upload_photos", description: "Attach up to 12 JPEG or PNG photos to an object. Each photo is {filename, data} with base64 data; about 14 MiB of photos fit in one call.", method: "POST", path: mcpTopology + "/photos", body: bodyOf[mcpPhotoUpload](), collection: "photos"},
	{name: "get_photo", description: "Fetch a photo as an image.", method: "GET", path: mcpTopology + "/photos/{photoId}"},
	{name: "update_photo", description: "Change a photo's display name or caption.", method: "PUT", path: mcpTopology + "/photos/{photoId}", body: bodyOf[updatePhotoRequest](), collection: "photos"},
	{name: "delete_photo", description: "Delete a photo and its file for good.", method: "DELETE", path: mcpTopology + "/photos/{photoId}"},
	{name: "get_diagnostics", description: "Show the server's build revision.", method: "GET", path: "/api/v1/diagnostics"},
}

type mcpPhotoUpload struct {
	TargetKind string `json:"targetKind"`
	TargetID   string `json:"targetId"`
	Photos     []struct {
		Filename string `json:"filename"`
		Data     string `json:"data"`
	} `json:"photos"`
}

var mcpPathParameter = regexp.MustCompile(`\{(\w+)\}`)

// argumentName gives the map ID a clearer name than the route's bare "id".
func argumentName(parameter string) string {
	if parameter == "id" {
		return "topologyId"
	}
	return parameter
}

// mcpSchema derives a JSON Schema from the type a route decodes, so the
// advertised arguments cannot drift from what the route accepts.
func mcpSchema(kind reflect.Type, seen map[reflect.Type]bool) map[string]any {
	if kind == reflect.TypeFor[time.Time]() {
		return map[string]any{"type": "string", "format": "date-time"}
	}
	switch kind.Kind() {
	case reflect.Pointer:
		return mcpSchema(kind.Elem(), seen)
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer"}
	case reflect.Slice, reflect.Array:
		return map[string]any{"type": "array", "items": mcpSchema(kind.Elem(), seen)}
	case reflect.Struct:
		if seen[kind] { // a type that contains itself is described once
			return map[string]any{"type": "object"}
		}
		seen[kind] = true
		defer delete(seen, kind)
		properties := map[string]any{}
		for index := range kind.NumField() {
			field := kind.Field(index)
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if name == "-" || !field.IsExported() {
				continue
			}
			if name == "" {
				name = field.Name
			}
			properties[name] = mcpSchema(field.Type, seen)
		}
		return map[string]any{"type": "object", "properties": properties}
	default:
		return map[string]any{}
	}
}

func (tool mcpTool) mutates() bool { return tool.method != "" && tool.method != http.MethodGet }

func (tool mcpTool) definition() map[string]any {
	properties := map[string]any{}
	required := []string{}
	for _, match := range mcpPathParameter.FindAllStringSubmatch(tool.path, -1) {
		properties[argumentName(match[1])] = map[string]any{"type": "string"}
		required = append(required, argumentName(match[1]))
	}
	for _, name := range tool.query {
		properties[name] = map[string]any{"type": "string"}
		required = append(required, name)
	}
	if tool.body != nil {
		properties["body"] = mcpSchema(tool.body, map[reflect.Type]bool{})
		required = append(required, "body")
	}
	if tool.mutates() && strings.HasPrefix(tool.path, mcpTopology) {
		properties["revision"] = map[string]any{"type": "integer", "description": "Map revision this change is based on; a newer stored revision is rejected."}
		properties["fullResult"] = map[string]any{"type": "boolean", "description": "Return the whole map instead of the touched objects."}
	}
	return map[string]any{
		"name": tool.name, "description": tool.description,
		"inputSchema": map[string]any{"type": "object", "properties": properties, "required": required},
		"annotations": map[string]any{
			"readOnlyHint": !tool.mutates(), "destructiveHint": tool.method == http.MethodDelete || tool.name == "replace_topology",
		},
	}
}

var mcpToolDefinitions = func() []map[string]any {
	definitions := make([]map[string]any, 0, len(mcpTools))
	for _, tool := range mcpTools {
		definitions = append(definitions, tool.definition())
	}
	return definitions
}()

type mcpRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		Name            string                     `json:"name"`
		Arguments       map[string]json.RawMessage `json:"arguments"`
		ProtocolVersion string                     `json:"protocolVersion"`
	} `json:"params"`
}

type mcpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func writeMCP(w http.ResponseWriter, status int, id json.RawMessage, result any, failure *mcpError) {
	response := map[string]any{"jsonrpc": "2.0", "id": nil} // JSON-RPC wants a null id when none could be read
	if len(id) > 0 {
		response["id"] = id
	}
	if failure != nil {
		response["error"] = failure
	} else {
		response["result"] = result
	}
	writeJSON(w, status, response)
}

func mcpNotAllowed(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Allow", http.MethodPost)
	writeError(w, http.StatusMethodNotAllowed, "the MCP endpoint accepts POST only")
}

// mcp serves the Model Context Protocol over stateless Streamable HTTP.
func (s *Server) mcp(w http.ResponseWriter, request *http.Request) {
	// A foreign page must not drive the endpoint through a browser.
	if request.Header.Get("Origin") != "" && !isSameOrigin(request) {
		writeError(w, http.StatusForbidden, "request origin is not allowed")
		return
	}
	scheme, secret, _ := strings.Cut(request.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") {
		secret = ""
	}
	secret = strings.TrimSpace(secret)
	principal, ok := s.auth.APITokenPrincipal(secret)
	if !ok {
		w.Header().Set("WWW-Authenticate", `Bearer realm="wiredraft"`)
		writeError(w, http.StatusUnauthorized, "a valid API token is required")
		return
	}
	if version := request.Header.Get("MCP-Protocol-Version"); version != "" && !slices.Contains(mcpProtocolVersions, version) {
		writeMCP(w, http.StatusBadRequest, nil, nil, &mcpError{
			Code: -32022, Message: "Unsupported protocol version",
			Data: map[string]any{"supported": mcpProtocolVersions, "requested": version},
		})
		return
	}
	extendReadDeadline(w, uploadReadTimeout) // photo uploads and whole maps outlast the default read timeout
	raw, err := io.ReadAll(http.MaxBytesReader(w, request.Body, maxTopologyRequestBody))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeMCP(w, http.StatusRequestEntityTooLarge, nil, nil, &mcpError{Code: -32600, Message: "request body is too large"})
		return
	}
	var message mcpRequest
	if err != nil || json.Unmarshal(raw, &message) != nil || message.Method == "" {
		writeMCP(w, http.StatusBadRequest, nil, nil, &mcpError{Code: -32700, Message: "invalid JSON-RPC message"})
		return
	}
	if len(message.ID) == 0 { // a notification expects no answer
		w.WriteHeader(http.StatusAccepted)
		return
	}
	serverInfo := map[string]any{"name": "wiredraft", "version": cmp.Or(BuildRevision, "development")}
	meta := map[string]any{"io.modelcontextprotocol/serverInfo": serverInfo}
	capabilities := map[string]any{"tools": map[string]any{}}
	switch message.Method {
	case "initialize":
		version := message.Params.ProtocolVersion
		if !slices.Contains(mcpProtocolVersions[1:], version) {
			version = mcpProtocolVersions[1]
		}
		writeMCP(w, http.StatusOK, message.ID, map[string]any{
			"protocolVersion": version, "capabilities": capabilities, "serverInfo": serverInfo, "instructions": mcpInstructions,
		}, nil)
	case "server/discover":
		writeMCP(w, http.StatusOK, message.ID, map[string]any{
			"resultType": "complete", "supportedVersions": mcpProtocolVersions[:1], "capabilities": capabilities,
			"instructions": mcpInstructions, "_meta": meta,
		}, nil)
	case "ping":
		writeMCP(w, http.StatusOK, message.ID, map[string]any{"resultType": "complete", "_meta": meta}, nil)
	case "tools/list":
		writeMCP(w, http.StatusOK, message.ID, map[string]any{"resultType": "complete", "tools": mcpToolDefinitions, "_meta": meta}, nil)
	case "tools/call":
		index := slices.IndexFunc(mcpTools, func(tool mcpTool) bool { return tool.name == message.Params.Name })
		if index < 0 {
			writeMCP(w, http.StatusOK, message.ID, nil, &mcpError{Code: -32602, Message: "unknown tool"})
			return
		}
		content, failed := s.callMCPTool(request, secret, principal, mcpTools[index], message.Params.Arguments)
		s.logger.Info("mcp tool call", "tool", mcpTools[index].name, "user_id", principal.UserID, "failed", failed)
		writeMCP(w, http.StatusOK, message.ID, map[string]any{
			"resultType": "complete", "content": []any{content}, "isError": failed, "_meta": meta,
		}, nil)
	default:
		writeMCP(w, http.StatusOK, message.ID, nil, &mcpError{Code: -32601, Message: "method not found"})
	}
}

func mcpText(text string) map[string]any { return map[string]any{"type": "text", "text": text} }

// stringArgument reads an argument given as a JSON string or number.
func stringArgument(arguments map[string]json.RawMessage, name string) string {
	var text string
	if json.Unmarshal(arguments[name], &text) == nil {
		return text
	}
	var number json.Number
	if json.Unmarshal(arguments[name], &number) == nil {
		return number.String()
	}
	return ""
}

// mcpRecorder collects the answer of the REST handler a tool runs.
type mcpRecorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (r *mcpRecorder) Header() http.Header { return r.header }
func (r *mcpRecorder) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
}
func (r *mcpRecorder) Write(data []byte) (int, error) {
	r.WriteHeader(http.StatusOK)
	return r.body.Write(data)
}

// callMCPTool runs the tool's REST route in-process as the token's account
// and reports its answer as tool content plus an error flag.
func (s *Server) callMCPTool(outer *http.Request, secret string, principal auth.Principal, tool mcpTool, arguments map[string]json.RawMessage) (map[string]any, bool) {
	if tool.method == "" { // get_account
		organizations, err := s.availableOrganizations(outer.Context(), principal)
		if err != nil {
			return mcpText("organizations are unavailable"), true
		}
		account, _ := json.Marshal(map[string]any{"username": principal.Username, "role": principal.Role, "organizations": organizations})
		return mcpText(string(account)), false
	}
	elementID := ""
	var missing string
	target := mcpPathParameter.ReplaceAllStringFunc(tool.path, func(placeholder string) string {
		parameter := strings.Trim(placeholder, "{}")
		value := stringArgument(arguments, argumentName(parameter))
		if value == "" {
			missing = argumentName(parameter)
		}
		if parameter != "id" {
			elementID = value
		}
		return url.PathEscape(value)
	})
	query := url.Values{}
	for _, name := range tool.query {
		if query.Set(name, stringArgument(arguments, name)); query.Get(name) == "" {
			missing = name
		}
	}
	if missing != "" {
		return mcpText("missing argument: " + missing), true
	}
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	body, contentType, created, err := mcpBody(tool, arguments["body"])
	if err != nil {
		return mcpText(err.Error()), true
	}
	inner, err := http.NewRequestWithContext(context.WithValue(outer.Context(), mcpTokenKey{}, secret), tool.method, target, bytes.NewReader(body))
	if err != nil {
		return mcpText("invalid arguments"), true
	}
	inner.Host, inner.RemoteAddr = outer.Host, outer.RemoteAddr
	inner.Header.Set("Content-Type", contentType)
	if revision := stringArgument(arguments, "revision"); revision != "" {
		inner.Header.Set("If-Match", `"rev-`+revision+`"`)
	}
	recorder := &mcpRecorder{header: http.Header{}}
	s.routes.ServeHTTP(recorder, inner)
	failed := recorder.status >= http.StatusMultipleChoices // a redirect means the IDs did not form a real route
	answer := recorder.body.Bytes()
	if mediaType := recorder.header.Get("Content-Type"); !failed && strings.HasPrefix(mediaType, "image/") {
		return map[string]any{"type": "image", "data": base64.StdEncoding.EncodeToString(answer), "mimeType": mediaType}, false
	}
	var full bool
	_ = json.Unmarshal(arguments["fullResult"], &full)
	if tool.mutates() && !failed && !full && !tool.spreads {
		answer = touchedObjects(answer, tool, elementID, created)
	}
	if len(bytes.TrimSpace(answer)) == 0 {
		answer = []byte(`{"status":` + strconv.Itoa(recorder.status) + `}`)
	}
	return mcpText(string(answer)), failed
}

// mcpBody encodes a tool's body argument the way its route reads it and
// reports how many objects a create call adds.
func mcpBody(tool mcpTool, raw json.RawMessage) (body []byte, contentType string, created int, err error) {
	if tool.body == nil {
		return nil, "", 0, nil
	}
	if len(raw) == 0 {
		return nil, "", 0, errors.New("missing argument: body")
	}
	switch tool.name {
	case "upload_photos":
		var upload mcpPhotoUpload
		if err := json.Unmarshal(raw, &upload); err != nil {
			return nil, "", 0, errors.New("invalid photo upload")
		}
		var form bytes.Buffer
		writer := multipart.NewWriter(&form)
		_ = writer.WriteField("targetKind", upload.TargetKind)
		_ = writer.WriteField("targetId", upload.TargetID)
		for _, photo := range upload.Photos {
			part, _ := writer.CreateFormFile("photos", photo.Filename)
			if _, err := io.Copy(part, base64.NewDecoder(base64.StdEncoding, strings.NewReader(photo.Data))); err != nil {
				return nil, "", 0, errors.New("photo data is not valid base64")
			}
		}
		_ = writer.Close()
		return form.Bytes(), writer.FormDataContentType(), len(upload.Photos), nil
	case "create_links":
		var batch struct {
			Links []json.RawMessage `json:"links"`
		}
		_ = json.Unmarshal(raw, &batch)
		created = len(batch.Links)
	default:
		created = 1
	}
	return raw, "application/json", created, nil
}

// touchedObjects shrinks a returned map to its revision and the objects the
// call created or changed, so drawing a large plan does not resend the whole
// map after every step.
func touchedObjects(answer []byte, tool mcpTool, elementID string, created int) []byte {
	var document map[string]json.RawMessage
	if json.Unmarshal(answer, &document) != nil || document["revision"] == nil || document["devices"] == nil {
		return answer // not a map: shares and similar answers are already small
	}
	summary := map[string]json.RawMessage{"id": document["id"], "name": document["name"], "revision": document["revision"]}
	var items []json.RawMessage
	if tool.collection != "" && json.Unmarshal(document[tool.collection], &items) == nil {
		switch {
		case elementID != "":
			items = slices.DeleteFunc(items, func(item json.RawMessage) bool {
				var element struct {
					ID any `json:"id"`
				}
				return json.Unmarshal(item, &element) != nil || fmt.Sprint(element.ID) != elementID
			})
		case tool.method == http.MethodPost:
			items = items[max(0, len(items)-created):]
		default:
			items = nil
		}
		if len(items) > 0 {
			summary[tool.collection], _ = json.Marshal(items)
		}
	}
	compact, _ := json.Marshal(summary)
	return compact
}

type createAPITokenRequest struct {
	Name string `json:"name"`
}

func (s *Server) listAPITokens(w http.ResponseWriter, request *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, s.auth.APITokens(principalFromRequest(request).UserID))
}

func (s *Server) createAPIToken(w http.ResponseWriter, request *http.Request) {
	var input createAPITokenRequest
	if err := decodeJSON(w, request, &input); err != nil {
		writeDecodeError(w, err, "invalid API token request")
		return
	}
	principal := principalFromRequest(request)
	if principal.IsGuest() {
		writeError(w, http.StatusForbidden, "guests cannot create API tokens")
		return
	}
	view, secret, err := s.auth.CreateAPIToken(request.Context(), principal.UserID, input.Name)
	switch {
	case errors.Is(err, auth.ErrInvalidAPITokenName):
		writeError(w, http.StatusBadRequest, "token name must contain 1 to 64 characters")
		return
	case errors.Is(err, auth.ErrAPITokenLimit):
		writeError(w, http.StatusConflict, "this account already has the maximum number of API tokens")
		return
	case err != nil:
		s.authFailure(w, err)
		return
	}
	s.logger.Info("api token created", "user_id", principal.UserID, "token_id", view.ID)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, map[string]any{"id": view.ID, "name": view.Name, "createdAt": view.CreatedAt, "token": secret})
}

func (s *Server) deleteAPIToken(w http.ResponseWriter, request *http.Request) {
	principal := principalFromRequest(request)
	if err := s.auth.DeleteAPIToken(request.Context(), principal.UserID, request.PathValue("tokenId")); err != nil {
		s.authFailure(w, err)
		return
	}
	s.logger.Info("api token revoked", "user_id", principal.UserID, "token_id", request.PathValue("tokenId"))
	w.WriteHeader(http.StatusNoContent)
}
