import { api, APIError } from "./api.js";
import { AppState, findPort } from "./state.js";
import { EditorLock, EditMode, requiredRequestCapability } from "./editor-lock.js";
import { bindEditorLockUI, lockedEditMessage } from "./editor-lock-ui.js";
import { CanvasEngine } from "./canvas.js";
import { nextCanvasTool } from "./canvas-interactions.js";
import { defaultCableProperties } from "./cable-defaults.js";
import { repatchEndpointLabel } from "./link-repatch.js";
import { arrangeRoom, assignRoom, leaveRoom, removeRoom, roomMembers, moveRoom, roomSpacing } from "./rooms.js";
import {
  GRAPHICS_STORAGE_KEY, GraphicsMode, graphicsProfileSummary, normalizeGraphicsMode,
} from "./graphics-quality.js";
import {
  loadStoredNavigationMode, NAVIGATION_STORAGE_KEY, NavigationMode, navigationGestureHints, navigationModeSummary,
  normalizeNavigationMode,
} from "./canvas-navigation.js";
import {
  TopologyCollaboration, absoluteShareURL, isRevisionConflict, validateDocumentationURL,
} from "./collaboration.js";
import { commentThreadsForAnchor, deletedAttachmentsWarning, selectedCommentAnchor } from "./plan-comments.js";
import {
  ServerCardTypes, defaultServerCards, instantiateGenericServerBack, serverCardType, serverSlotCapacity,
} from "./server-cards.js";
import {
  availablePatchPanelPorts, isRearPanelLink, panelMapAvailability, patchPanelDevices,
  planPatchPanelMapping, planRearPanelLinkUpdate, RearChannelType,
} from "./patch-panels.js";
import { installedHardwareFace, normalizeRackFace, RackFace, showsBothRackFaces, usedRackUnits } from "./rack.js";
import { resolveModelFaceplate } from "./faceplate-models.js";
import { defaultGroupInput, groupForLink, planLinkGroup } from "./link-groups.js";
import { describeLinkGroupMembers } from "./link-group-display.js";
import {
  defaultLinkConfiguration, isLinkConfigurationScopeSynchronized, isPhysicalOnlyLinkScope, isPhysicalOnlyPort, linkConfigurationScope, normalizeLinkConfiguration,
} from "./link-configuration.js";
import {
  FirewallClusterModes, buildFirewallCluster, firewallClusterCandidates, firewallClusterForDevice,
  firewallClusterModeLabel, firewallClusterRole,
} from "./firewall-clusters.js";
import {
  SwitchSystemModes, buildSwitchSystem, logicalDeviceCount, switchSystemCandidates,
  switchSystemForDevice, switchSystemModeLabel,
} from "./switch-systems.js";
import { AutosaveController } from "./autosave.js";
import { DraftRecovery } from "./draft-recovery.js";
import { askToLeave, downloadDraft, renderRecovery } from "./save-recovery-ui.js";
import { applyPlacements, placementChanges, TopologyWriteQueue } from "./placement-sync.js";
import { planRackReplacement, newDevicePlacement } from "./rack-placement.js";
import { ToastQueue } from "./toast-queue.js";
import { topologySize, topologySizeMessage } from "./topology-size.js";
import { TopologyMinimap } from "./minimap.js";
import { renderTopologyTree, searchInstalledDevices } from "./topology-tree.js";
import {
  ACTIVE_MAP_STORAGE_KEY, nextMapName, preferredTopologyID, topologyOptionLabel,
} from "./maps.js";
import {
  ALL_ORGANIZATIONS_SCOPE, ORGANIZATION_SCOPE_STORAGE_KEY, organizationForNewTopology,
  organizationScopeOptions, resolveOrganizationScope, selectableOrganizations, topologiesForOrganizationScope,
} from "./organizations.js";
import { escapeHTML } from "./escape-html.js";

const editLock = new EditorLock();
const state = new AppState({ editLock });
const topologyWrites = new TopologyWriteQueue();
const pendingPlacements = new Set();
api.setRevisionProvider(() => state.topology?.revision);
const cableMediaTypes = ["CAT5E", "CAT6", "CAT6A", "COAX", "FIBER", "SMF", "MMF", "DAC", "AOC", "TWINAX", "TELEPHONE", "SAS", "POWER"];
const elements = Object.fromEntries([
  "topology-select", "topology-count", "topology-dialog", "topology-form", "topology-dialog-title", "topology-dialog-note",
  "topology-submit-button", "delete-topology-button", "map-template-field", "location-options", "edit-topology-button",
  "connection-status", "topology-name", "topology-scope", "rack-count", "device-count", "physical-device-count", "link-count", "vlan-count",
  "workspace", "selection-inspector", "vlan-palette", "analysis-count", "analysis-list", "stp-count", "stp-list", "inspector-empty", "inspector-content", "zoom-readout",
  "pointer-readout", "toast", "device-dialog", "device-form", "vlan-modal", "vlan-form", "vlan-manager-list",
  "trace-dialog", "trace-form", "rack-dialog", "rack-form", "static-server-dialog", "static-server-form",
  "server-card-list", "server-card-count", "server-back-preview", "install-server-button",
  "patch-panel-dialog", "patch-panel-form", "patch-panel-profile-summary", "patch-panel-map-dialog", "patch-panel-map-form",
  "patch-map-target-end", "patch-map-count", "patch-map-pairs", "patch-map-error", "create-patch-map-button",
  "link-group-dialog", "link-group-form", "link-group-summary", "switch-system-dialog", "switch-system-form",
  "repatch-dialog", "repatch-form", "repatch-summary",
  "rack-placement-dialog", "rack-placement-form", "rack-placement-summary",
  "switch-system-members", "switch-system-member-count", "firewall-cluster-dialog", "firewall-cluster-form",
  "firewall-cluster-members", "firewall-cluster-member-count", "import-file", "catalog-file",
  "graphics-quality", "graphics-quality-detail", "navigation-mode", "navigation-mode-detail", "navigation-readout",
  "navigation-pan-gesture", "navigation-zoom-gesture", "export-menu",
  "autosave-menu", "autosave-enabled", "autosave-interval", "save-state-label", "loading-skeleton",
  "topology-tree", "topology-size-warning", "topology-minimap", "annotation-dialog", "annotation-form",
  "resources-dialog", "documentation-list", "documentation-form", "documentation-preview",
  "share-list", "share-form", "resource-target",
  "account-menu", "account-name", "account-role", "account-avatar", "account-scope",
  "organization-scope-toggle", "organization-scope-list", "manage-users-button", "manage-organizations-button",
  "photo-dialog", "photo-manager-count", "photo-manager-list", "photo-preview", "photo-preview-meta",
  "photo-details-form", "delete-photo-button",
  "trace-session", "trace-session-label", "close-trace", "dual-face-all-button",
].map((id) => [id, document.getElementById(id)]));

const canvas = new CanvasEngine(document.getElementById("diagram-canvas"), state, {
  onPointer: (point, zoom) => {
    elements["zoom-readout"].textContent = `${Math.round(zoom * 100)}%`;
    elements["pointer-readout"].textContent = `X ${Math.round(point.x).toString().padStart(4, "0")} · Y ${Math.round(point.y).toString().padStart(4, "0")}`;
  },
  onDevicesUpdate: (devices, snapshot) => savePlacements(snapshot, "devices", devices),
  onRackPlacementRequest: requestRackPlacement,
  onDeviceCreateRequest: openDeviceContextMenu,
  onRackUpdate: (rack, snapshot) => savePlacements(snapshot, "racks", [rack]),
  onRoomUpdate: (roomID, dx, dy) => updateRoomFrom(topology => moveRoom(topology, roomID, dx, dy)),
  onLinkCreate: createLink,
  onLinkRepatch: requestCableRepatch,
  onLinkDelete: deleteLink,
  onLinkGroupRequest: openLinkGroupDialog,
  onViewChange: () => minimap?.draw(),
  onNavigationInput: renderNavigationInput,
  onAnnotationCreate: createAnnotation,
  onAnnotationTextRequest: openTextAnnotationDialog,
  onToolChange: renderCanvasToolState,
}, { graphicsMode: loadGraphicsMode(), navigationMode: loadNavigationMode() });

const notifications = new ToastQueue(elements.toast);
api.setMutationGuard((path, method, body) => {
  editLock.checkExpiry();
  const before = structuredClone(canvas.drag?.snapshot || canvas.rackDrag?.snapshot || canvas.roomDrag?.snapshot || state.topology);
  const capability = requiredRequestCapability(path, method, body, before);
  if (capability && !editLock.allows(capability)) {
    const error = new Error(lockedEditMessage(capability));
    error.name = "EditorLockedError";
    throw error;
  }
  return (result) => {
    if (method === "PUT" && /^\/api\/v1\/topologies\/[^/]+$/.test(path) && result?.id && Array.isArray(result.devices)) {
      drafts?.acknowledge(JSON.parse(body));
    }
    if (before && result?.id === before.id && Array.isArray(result.devices) && state.topology?.id === before.id) editLock.recordChange(before, result);
  };
});
const minimap = new TopologyMinimap(elements["topology-minimap"], canvas, state);
const autosave = new AutosaveController(async (_reason, version) => {
  // Keep autosave pending while a gesture or another write owns the current revision.
  if (topologyWrites.pending || canvas.drag || canvas.rackDrag || canvas.roomDrag) return false;
  return topologyWrites.run(() => saveTopologySnapshot(version));
}, { storage: globalThis.localStorage });
let pendingAnnotationPoint = null;
let pendingRepatch = null;
let pendingRackPlacement = null;
let pendingDeviceTarget = null;
let pendingRackTarget = null;
let deviceContextTarget = null;
let pendingRoomPoint = null;
let catalogModulePromise = null;
let catalogModule = null;
let exportModulePromise = null;
let analysisUIModulePromise = null;
let shareEntries = [];
let createdShareURL = "";
let topologySummaries = [];
let sessionInfo = null;
let drafts = null;
let leavingMap = false;
let activeOrganizationScope = "";
let activePhotoID = "";

let pendingServerCards = [];
let serverCardSequence = 0;

const events = new TopologyCollaboration({
  onTopology: (topology) => {
    // A matching write response acknowledges its draft before its own SSE echo is applied.
    return topologyWrites.tail.then(() => {
      if (topology.id === state.topology?.id) {
        receiveTopology(topology);
        queueAnalysis();
      }
    }).catch(showError);
  },
  onStatus: (status) => setConnectionStatus(status),
  onRevisionGap: () => resyncActiveTopology().catch(showError),
  onOpen: () => resyncActiveTopology().catch(showError),
});

let analysisTimer = 0;
let lastSizeSignature = "";
let resyncPromise = null;

async function resyncActiveTopology() {
  const topologyID = state.topology?.id;
  if (!topologyID) return;
  if (resyncPromise) return resyncPromise;
  resyncPromise = api.getTopology(topologyID).then(async (topology) => {
    await topologyWrites.tail;
    if (state.topology?.id !== topologyID) return;
    receiveTopology(topology);
    queueAnalysis();
  }).finally(() => {
    resyncPromise = null;
  });
  return resyncPromise;
}

state.addEventListener("change", ({ detail }) => {
  if (detail.kind === "topology") renderTopology();
  if (detail.kind === "selection" || detail.kind === "topology") {
    renderInspector();
    renderNavigator();
  }
  if (detail.kind === "analysis" || detail.kind === "topology") renderAnalysis();
  if (["trace", "topology"].includes(detail.kind)) renderTraceSession();
  if (["rack-view", "topology"].includes(detail.kind)) renderDualFaceControls();
  if (["rack-view", "room-view"].includes(detail.kind)) renderInspector();
  if (detail.kind === "topology" && elements["resources-dialog"]?.open) renderResources();
  if (detail.kind === "topology" && elements["photo-dialog"]?.open) renderPhotoManager();
});
elements["close-trace"]?.addEventListener("click", () => state.setTrace([]));
autosave.addEventListener("status", ({ detail }) => {
  if (detail.capture) {
    drafts?.capture(state.topology);
    renderRecovery(drafts, document.getElementById("draft-recovery"), () => renderSaveStatus());
  }
  renderSaveStatus(detail);
  if (detail.error && !isRevisionConflict(detail.error)) showError(detail.error);
});

const editorLockUI = bindEditorLockUI({ lock: editLock, state, canvas, notify: toast });
bindControls();
document.getElementById("download-draft-button").addEventListener("click", () => {
  if (state.topology) downloadDraft(state.topology);
});
window.addEventListener("beforeunload", (event) => {
  if (!autosave.isDirty && !autosave.isSaving && !topologyWrites.pending && !drafts?.entries.length) return;
  event.preventDefault();
  event.returnValue = "";
});
initialize().catch(showError);

/**
 * Queue an own server write so its event echo applies after the response and keeps undo history.
 * Undo saves a whole older snapshot, so a write to anything but photos and comments (which the
 * server keeps on replace) passes { remember: true } to become its own undo step.
 */
function ownWrite(call, options) {
  return topologyWrites.run(async () => {
    const topology = await call();
    applyTopology(topology, options);
    return topology;
  });
}

/** All server snapshots pass here before replacing a local unsaved document. */
function applyTopology(topology, options) {
  const accepted = drafts?.accept(topology);
  state.setTopology(topology, options);
  if (accepted) autosave.markSaved({ persisted: false });
  renderRecovery(drafts, document.getElementById("draft-recovery"), () => renderSaveStatus());
  renderSaveStatus();
}

async function canLeaveMap() {
  if (leavingMap) return false;
  leavingMap = true;
  try {
    await topologyWrites.tail;
    if (!autosave.isDirty) return true;
    const choice = await askToLeave(document.getElementById("leave-map-dialog"));
    if (choice === "discard") {
      drafts?.discardPending(state.topology?.id);
      autosave.markSaved({ persisted: false });
      return true;
    }
    if (choice === "save") return await saveNow();
    return false;
  } catch (error) {
    showError(error);
    return false;
  } finally { leavingMap = false; }
}

async function initialize() {
  elements["loading-skeleton"].hidden = false;
  sessionInfo = await api.authStatus();
  if (!sessionInfo.authenticated) {
    window.location.replace("/login");
    return;
  }
  api.setCSRFToken(sessionInfo.csrfToken);
  drafts = new DraftRecovery(`${sessionInfo.role}:${sessionInfo.userId || sessionInfo.username}`);
  renderRecovery(drafts, document.getElementById("draft-recovery"), () => renderSaveStatus());
  activeOrganizationScope = resolveOrganizationScope(sessionInfo, rememberedOrganizationScope());
  rememberOrganizationScope(activeOrganizationScope);
  renderAccountSession();
  topologySummaries = await api.listTopologies();
  const visibleTopologies = fillTopologySelect(topologySummaries);
  if (!topologySummaries.length) {
    const organization = organizationForNewTopology(sessionInfo, activeOrganizationScope);
    if (!organization && sessionInfo.role !== "guest") {
      clearActiveTopologyForScope();
      return;
    }
    const created = await api.createTopology({
      name: "Untitled topology", template: "demo", ...(organization ? { organizationId: organization.id } : {}),
    });
    topologySummaries = await api.listTopologies();
    fillTopologySelect(topologySummaries);
    await loadTopology(created.id);
    return;
  }
  if (!visibleTopologies.length) {
    clearActiveTopologyForScope();
    return;
  }
  await loadTopology(preferredTopologyID(visibleTopologies, rememberedTopologyID()));
  requestAnimationFrame(() => canvas.fit());
}

async function loadTopology(id) {
  if (state.topology && !await canLeaveMap()) {
    elements["topology-select"].value = state.topology.id;
    return false;
  }
  editLock.setMode(EditMode.READ_ONLY, "map");
  canvas.cancelInteraction();
  elements["loading-skeleton"].hidden = false;
  events.close();
  setConnectionStatus("connecting");
  let topology = await api.getTopology(id);
  state.history = [];
  state.future = [];
  activePhotoID = "";
  state.selection = null;
  state.setTrace([]);
  state.setAllRacksDualFace(false);
  setMapControlsAvailable(true);
  applyTopology(topology);
  autosave.markSaved({ persisted: false });
  elements["topology-select"].value = id;
  rememberTopologyID(id);
  events.connect(topology);
  await refreshAnalysis();
  elements["loading-skeleton"].hidden = true;
  minimap.draw();
}

function renderTraceSession() {
  if (!elements["trace-session"]) return;
  const linkIDs = state.traceLinkIDs || new Set();
  elements["trace-session"].hidden = linkIDs.size === 0;
  if (!linkIDs.size || !state.topology) return;
  const deviceByID = new Map(state.topology.devices.map((device) => [device.id, device]));
  const rackIDs = new Set();
  for (const link of state.topology.links) {
    if (!linkIDs.has(link.id)) continue;
    for (const deviceID of [link.sourceDeviceId, link.targetDeviceId]) {
      const rackID = deviceByID.get(deviceID)?.rackId;
      if (rackID) rackIDs.add(rackID);
    }
  }
  elements["trace-session-label"].textContent = `TRACE VIEW · ${linkIDs.size} CABLE${linkIDs.size === 1 ? "" : "S"} · ${rackIDs.size} RACK${rackIDs.size === 1 ? "" : "S"} EXPANDED`;
}

function renderDualFaceControls() {
  const button = elements["dual-face-all-button"];
  if (!button) return;
  const rackIDs = (state.topology?.racks || []).map((rack) => rack.id);
  const allExpanded = rackIDs.length > 0 && rackIDs.every((rackID) => state.isRackDualFace(rackID));
  button.disabled = rackIDs.length === 0;
  button.setAttribute("aria-pressed", String(allExpanded));
  button.textContent = allExpanded ? "COLLAPSE ALL" : "EXPAND ALL";
  button.title = allExpanded
    ? "Close the editable front and rear elevations for every rack"
    : "Show editable front and rear elevations for every rack";
}

function fillTopologySelect(topologies) {
  const visible = topologiesForOrganizationScope(topologies, activeOrganizationScope, sessionInfo);
  const options = visible.map((topology) => {
    const option = document.createElement("option");
    option.value = topology.id;
    option.textContent = topologyOptionLabel(topology);
    return option;
  });
  if (!options.length) {
    const empty = new Option("NO MAPS IN THIS SCOPE", "");
    empty.disabled = true;
    empty.selected = true;
    options.push(empty);
  }
  elements["topology-select"].replaceChildren(...options);
  elements["topology-select"].disabled = visible.length === 0;
  elements["topology-count"].textContent = `${visible.length} MAP${visible.length === 1 ? "" : "S"}`;
  refreshTopologyScopeOptions();
  return visible;
}

function rememberedOrganizationScope() {
  try {
    return localStorage.getItem(ORGANIZATION_SCOPE_STORAGE_KEY) || "";
  } catch {
    return "";
  }
}

function rememberOrganizationScope(scope) {
  try {
    if (scope) localStorage.setItem(ORGANIZATION_SCOPE_STORAGE_KEY, scope);
    else localStorage.removeItem(ORGANIZATION_SCOPE_STORAGE_KEY);
  } catch {
    // Storage can be unavailable in private or embedded browsing contexts.
  }
}

function clearActiveTopologyForScope() {
  events.close();
  state.history = [];
  state.future = [];
  state.selection = null;
  state.setTrace([]);
  state.setAnalysis({ issues: [], loops: [], stp: [] });
  applyTopology(null);
  setMapControlsAvailable(false);
  const scope = organizationScopeOptions(sessionInfo).find(({ id }) => id === activeOrganizationScope);
  const label = scope?.name || "CURRENT SCOPE";
  elements["topology-name"].textContent = "NO NETWORK MAPS";
  elements["topology-scope"].textContent = `${label.toUpperCase()} · READY FOR FIRST MAP`;
  for (const id of ["rack-count", "device-count", "link-count", "vlan-count"]) elements[id].textContent = "0";
  elements["physical-device-count"].textContent = "";
  elements["topology-tree"].replaceChildren();
  elements["vlan-palette"].replaceChildren();
  elements["loading-skeleton"].hidden = true;
  document.title = `${label} · WireDraft`;
  canvas.invalidate();
}

function setMapControlsAvailable(available) {
  document.getElementById("duplicate-topology-button").disabled = !available;
  document.getElementById("inventory-search").disabled = !available;
  elements["edit-topology-button"].disabled = !available;
  elements["export-menu"].hidden = !available;
  document.querySelectorAll(".toolbar > button").forEach((button) => { button.disabled = !available; });
}

async function selectOrganizationScope(scope) {
  const resolved = resolveOrganizationScope(sessionInfo, scope);
  if (!resolved || resolved === activeOrganizationScope) {
    closeOrganizationScopeList();
    return;
  }
  if (!await canLeaveMap()) return;
  activeOrganizationScope = resolved;
  rememberOrganizationScope(resolved);
  renderAccountSession();
  const visible = fillTopologySelect(topologySummaries);
  closeOrganizationScopeList();
  elements["account-menu"].open = false;
  if (visible.some(({ id }) => id === state.topology?.id)) {
    elements["topology-select"].value = state.topology.id;
    return;
  }
  if (!visible.length) {
    clearActiveTopologyForScope();
    return;
  }
  await loadTopology(preferredTopologyID(visible, rememberedTopologyID()));
  requestAnimationFrame(() => canvas.fit());
}

function rememberedTopologyID() {
  try {
    return localStorage.getItem(ACTIVE_MAP_STORAGE_KEY) || "";
  } catch {
    return "";
  }
}

function rememberTopologyID(id) {
  try {
    localStorage.setItem(ACTIVE_MAP_STORAGE_KEY, id);
  } catch {
    // Storage can be unavailable in private or embedded browsing contexts.
  }
}

function openTopologyDialog() {
  const form = elements["topology-form"];
  const isGuest = sessionInfo?.role === "guest";
  form.reset();
  form.elements.location.readOnly = false;
  form.elements.location.required = true;
  form.dataset.mode = "create";
  form.elements.name.value = nextMapName(topologySummaries);
  const organization = organizationForNewTopology(sessionInfo, activeOrganizationScope);
  refreshTopologyScopeOptions(organization?.id || "");
  form.elements.organizationId.disabled = isGuest;
  form.elements.location.value = "";
  elements["topology-dialog-title"].textContent = "CREATE NETWORK MAP";
  elements["topology-dialog-note"].textContent = isGuest
    ? "Create an independent map in the Guest workspace. Add a location label for easier navigation."
    : "Create an independent topology inside one organization and location.";
  elements["map-template-field"].hidden = false;
  elements["delete-topology-button"].hidden = true;
  elements["topology-submit-button"].value = "create";
  elements["topology-submit-button"].textContent = "CREATE + OPEN MAP";
  elements["topology-dialog"].showModal();
  requestAnimationFrame(() => form.elements.name.select());
}

function openEditTopologyDialog() {
  if (!state.topology) return;
  const form = elements["topology-form"];
  const isGuest = sessionInfo?.role === "guest";
  form.reset();
  form.elements.location.readOnly = false;
  form.elements.location.required = true;
  form.dataset.mode = "edit";
  form.elements.name.value = state.topology.name || "";
  refreshTopologyScopeOptions(state.topology.organizationId || "");
  form.elements.organizationId.disabled = isGuest;
  form.elements.location.value = state.topology.location || "";
  elements["topology-dialog-title"].textContent = "EDIT MAP ASSIGNMENT";
  elements["topology-dialog-note"].textContent = isGuest
    ? "Guest access can rename this map and its location; organization ownership remains unchanged."
    : "Assign this map to one organization and one of its locations. An organization may own any number of locations.";
  elements["map-template-field"].hidden = true;
  elements["delete-topology-button"].hidden = false;
  elements["topology-submit-button"].value = "save";
  elements["topology-submit-button"].textContent = "SAVE MAP ASSIGNMENT";
  elements["topology-dialog"].showModal();
  requestAnimationFrame(() => (isGuest ? form.elements.location : form.elements.organizationId).focus());
}

function openDuplicateTopologyDialog() {
  if (!state.topology) return;
  // The server refuses this copy; stop before the leave prompt can discard unsaved edits.
  if (sessionInfo?.role === "guest" && state.topology.photos?.length) {
    toast("Sign in with an account to copy a map with photos.");
    return;
  }
  openTopologyDialog();
  const form = elements["topology-form"];
  form.dataset.mode = "duplicate";
  form.dataset.sourceId = state.topology.id;
  form.elements.name.value = `${state.topology.name.slice(0, 110)} (copy)`;
  refreshTopologyScopeOptions(state.topology.organizationId);
  form.elements.organizationId.disabled = true;
  form.elements.location.value = state.topology.location || "";
  form.elements.location.readOnly = true;
  form.elements.location.required = false;
  elements["map-template-field"].hidden = true;
  elements["topology-dialog-title"].textContent = "DUPLICATE MAP";
  elements["topology-dialog-note"].textContent = "Copy the saved map, equipment, comments, documents and photos into the same organization. Share links are not copied. Save pending edits when prompted to include them.";
  elements["topology-submit-button"].textContent = "CREATE + OPEN COPY";
}

function refreshTopologyScopeOptions(selectedOrganizationID = "") {
  const form = elements["topology-form"];
  const select = form.elements.organizationId;
  const organizations = selectableOrganizations(sessionInfo);
  const fallback = organizationForNewTopology(sessionInfo, activeOrganizationScope);
  const selected = organizations.some(({ id }) => id === selectedOrganizationID) ? selectedOrganizationID : fallback?.id || "";
  select.replaceChildren(...organizations.map((organization) => new Option(
    `${organization.name}${organization.isDefault ? " · DEFAULT" : ""}`, organization.id,
  )));
  select.value = selected;
  form.elements.organization.value = organizations.find(({ id }) => id === selected)?.name || "";
  const locations = [...new Set(topologySummaries
    .filter(({ organizationId }) => organizationId === selected)
    .map(({ location }) => String(location || "").trim())
    .filter(Boolean))].sort((left, right) => left.localeCompare(right));
  elements["location-options"].replaceChildren(...locations.map((location) => {
    const option = document.createElement("option");
    option.value = location;
    return option;
  }));
}

async function submitTopologyDialog(event) {
  event.preventDefault();
  const form = event.currentTarget;
  const submit = elements["topology-submit-button"];
  const data = new FormData(form);
  const organizationId = String(data.get("organizationId") || state.topology?.organizationId || "");
  const metadata = {
    name: String(data.get("name")).trim(),
    organizationId,
    location: String(data.get("location")).trim(),
  };
  submit.disabled = true;
  try {
    if (form.dataset.mode === "duplicate") {
      const sourceID = form.dataset.sourceId;
      if (!await canLeaveMap()) return;
      const source = await api.getTopology(sourceID);
      const created = await api.duplicateTopology(sourceID, metadata.name, source.revision);
      topologySummaries = await api.listTopologies();
      fillTopologySelect(topologySummaries);
      elements["topology-dialog"].close();
      await loadTopology(created.id);
      requestAnimationFrame(() => canvas.fit());
      toast(`Map duplicated · ${created.name}`);
      return;
    }
    if (form.dataset.mode === "edit") {
      const updated = await ownWrite(() => api.replaceTopology({ ...state.topology, ...metadata }), { remember: true });
      autosave.markSaved();
      await refreshMapNavigation(updated);
      elements["topology-dialog"].close();
      toast(`Map assignment saved · ${updated.organization} / ${updated.location}`);
      return;
    }
    if (!await canLeaveMap()) return;
    const created = await api.createTopology({
      ...metadata,
      template: String(data.get("template")),
    });
    topologySummaries = await api.listTopologies();
    fillTopologySelect(topologySummaries);
    elements["topology-dialog"].close();
    await loadTopology(created.id);
    requestAnimationFrame(() => canvas.fit());
    toast(`Map created · ${created.name}`);
  } finally {
    submit.disabled = false;
  }
}

async function deleteTopology() {
  const topology = state.topology;
  if (!topology || !window.confirm(`Delete ${topology.name}, all objects, and every uploaded photo? This cannot be undone.`)) return;
  await api.deleteTopology(topology.id, topology.revision);
  drafts?.discardPending(topology.id);
  autosave.markSaved({ persisted: false });
  elements["topology-dialog"].close();
  topologySummaries = await api.listTopologies();
  if (!topologySummaries.length) {
    const organization = organizationForNewTopology(sessionInfo, activeOrganizationScope);
    if (!organization && sessionInfo.role !== "guest") {
      clearActiveTopologyForScope();
      toast("Map deleted · no organization access remains");
      return;
    }
    const created = await api.createTopology({
      name: "Untitled topology", template: "blank", ...(organization ? { organizationId: organization.id } : {}),
    });
    topologySummaries = await api.listTopologies();
    fillTopologySelect(topologySummaries);
    await loadTopology(created.id);
  } else {
    const visible = fillTopologySelect(topologySummaries);
    if (visible.length) await loadTopology(visible[0].id);
    else clearActiveTopologyForScope();
  }
  toast(`Map deleted · protected media removed`);
}

function renderTopology() {
  const topology = state.topology;
  if (!topology) return;
  elements["topology-name"].textContent = topology.name;
  elements["topology-scope"].textContent = topology.organization
    ? [topology.organization, topology.location].filter(Boolean).join(" · ")
    : "UNASSIGNED ORGANIZATION";
  elements["rack-count"].textContent = (topology.racks || []).length;
  const logicalCount = logicalDeviceCount(topology);
  elements["device-count"].textContent = logicalCount;
  elements["physical-device-count"].textContent = logicalCount === topology.devices.length ? "" : `${topology.devices.length} PHYS`;
  document.getElementById("device-count-stat").title = `${logicalCount} logical units · ${topology.devices.length} physical devices`;
  elements["link-count"].textContent = topology.links.length;
  elements["vlan-count"].textContent = topology.vlans.length;
  document.title = `${autosave.isDirty ? "● " : ""}${topology.name} · WireDraft`;
  elements["vlan-palette"].replaceChildren(...topology.vlans.map((vlan) => {
    const row = document.createElement("div");
    row.className = "vlan-chip";
    row.style.setProperty("--vlan-color", vlan.colorHex);
    row.innerHTML = `<i></i><b>${vlan.id}</b><span>${escapeHTML(vlan.name)}</span>`;
    return row;
  }));
  renderVLANManager();
  fillTraceForm();
  refreshPatchPanelControls();
  renderTopologySize();
  minimap.draw();
  renderGraphicsQuality();
  renderNavigationInput();
}

function renderNavigator() {
  if (!state.topology) return;
  const search = document.getElementById("inventory-search");
  if (search.dataset.mapId !== state.topology.id) {
    search.value = "";
    search.dataset.mapId = state.topology.id;
  }
  renderTopologyTree(elements["topology-tree"], state.topology, state.selection, (type, id) => {
    if (type === "room") { state.select("room", id); canvas.focusRoom(id); return; }
    if (type === "device") {
      state.select("device", id);
      canvas.focusDevices([id]);
      return;
    }
    if (type === "vlan") {
      const related = state.topology.links.filter((link) => (link.vlanIds || []).includes(Number(id))).map((link) => link.id);
      state.setTrace(related);
      toast(`${related.length} VLAN ${id} cable${related.length === 1 ? "" : "s"} highlighted`);
    }
  }, search.value);
  const status = document.getElementById("inventory-search-status");
  status.hidden = !search.value.trim();
  status.textContent = `${searchInstalledDevices(state.topology, search.value).length} matching devices`;
}

function renderTopologySize() {
  const signature = `${state.topology.devices.length}:${state.topology.links.length}:${state.topology.devices.reduce((sum, device) => sum + device.ports.length, 0)}:${state.topology.annotations?.length || 0}`;
  if (signature === lastSizeSignature) return;
  lastSizeSignature = signature;
  const size = topologySize(state.topology);
  const message = topologySizeMessage(size);
  elements["topology-size-warning"].hidden = !message;
  elements["topology-size-warning"].dataset.level = size.level;
  elements["topology-size-warning"].textContent = message;
}

function renderSaveStatus(status = autosave) {
  const stateName = status.isSaving ? "saving" : status.error ? "failed" : drafts?.recoveries.length ? "recovery" : status.isDirty ? "dirty" : "saved";
  const settings = status.settings || status;
  elements["autosave-menu"].dataset.state = stateName;
  elements["autosave-menu"].querySelector("summary").setAttribute(
    "aria-label",
    `${stateName}. Autosave ${settings.enabled ? "on" : "off"}. Open autosave settings`,
  );
  elements["save-state-label"].textContent = stateName === "failed" ? "SAVE FAILED" : stateName.toUpperCase();
  elements["autosave-menu"].querySelector("small").textContent = settings.enabled ? `AUTO · ${settings.intervalSeconds}s` : "AUTOSAVE OFF";
  elements["autosave-enabled"].checked = settings.enabled;
  elements["autosave-interval"].value = String(settings.intervalSeconds);
  document.getElementById("save-detail").textContent = status.error?.message || (status.lastSavedAt
    ? `Last saved at ${new Date(status.lastSavedAt).toLocaleTimeString()}` : "No save in this session yet.");
  document.getElementById("save-now-button").firstChild.textContent = status.error ? "RETRY SAVE " : "SAVE NOW ";
  if (state.topology) document.title = `${status.isDirty ? "● " : ""}${state.topology.name} · WireDraft`;
}

function loadGraphicsMode() {
  try {
    return normalizeGraphicsMode(localStorage.getItem(GRAPHICS_STORAGE_KEY));
  } catch {
    return GraphicsMode.AUTO;
  }
}

function loadNavigationMode() {
  return loadStoredNavigationMode(localStorage);
}

function renderGraphicsQuality() {
  const profile = canvas.graphicsProfile();
  elements["graphics-quality"].value = canvas.graphicsMode;
  elements["graphics-quality-detail"].textContent = graphicsProfileSummary(profile);
  elements["graphics-quality-detail"].dataset.mode = profile.resolvedMode;
}

function renderNavigationInput(input = {}) {
  const mode = canvas.navigationMode;
  const detectedInput = input.detectedMode || canvas.lastDetectedNavigationMode;
  const detectedMode = mode === NavigationMode.AUTO &&
    [NavigationMode.TRACKPAD, NavigationMode.MOUSE].includes(detectedInput) ? detectedInput : "";
  const hints = navigationGestureHints(mode);
  elements["navigation-mode"].value = mode;
  elements["navigation-mode-detail"].textContent = navigationModeSummary(mode);
  elements["navigation-pan-gesture"].textContent = hints.pan;
  elements["navigation-zoom-gesture"].textContent = hints.zoom;
  elements["navigation-readout"].textContent = detectedMode
    ? `AUTO · ${detectedMode.toUpperCase()}`
    : `${mode.toUpperCase()} NAV`;
  elements["navigation-readout"].dataset.mode = detectedMode || mode;
}

async function renderAnalysis() {
  analysisUIModulePromise ||= import("./analysis-ui.js");
  const { analysisView, analysisTargets } = await analysisUIModulePromise;
  const view = analysisView(state.analysis);
  elements["analysis-count"].textContent = view.countText;
  elements["analysis-list"].innerHTML = view.markup;
  elements["analysis-list"].querySelectorAll("[data-analysis-index]").forEach((button) => {
    button.addEventListener("click", () => {
      const targets = analysisTargets(state.analysis, state.topology, Number(button.dataset.analysisIndex));
      state.setTrace(targets.linkIds);
      if (targets.linkIds.length) state.select("link", targets.linkIds[0]);
      else if (targets.deviceIds.length) state.select("device", targets.deviceIds[0]);
      canvas.focusDevices(targets.deviceIds);
      if (!targets.deviceIds.length) toast("The affected equipment is no longer in this map. Refresh analysis.");
    });
  });
  elements["stp-count"].textContent = view.stpCountText;
  elements["stp-list"].innerHTML = view.stpMarkup;
  elements["stp-list"].querySelectorAll("[data-stp-links]").forEach((button) => {
    button.addEventListener("click", () => {
      const linkIDs = button.dataset.stpLinks.split(",").filter(Boolean);
      state.setTrace(linkIDs);
      toast(linkIDs.length ? `STP convergence path highlighted · ${linkIDs.length} physical link${linkIDs.length === 1 ? "" : "s"}` : "This bridge is the STP root");
    });
  });
}

function renderInspector() {
  const topology = state.topology;
  const selection = state.selection;
  const inspectorVisible = Boolean(topology && selection);
  elements.workspace.classList.toggle("inspector-collapsed", !inspectorVisible);
  elements["selection-inspector"].hidden = !inspectorVisible;
  elements["inspector-empty"].hidden = Boolean(selection);
  elements["inspector-content"].hidden = !selection;
  if (!topology || !selection) {
    elements["inspector-content"].replaceChildren();
    return;
  }
  if (selection.type === "port") renderPortInspector(selection.id);
  if (selection.type === "rack") renderRackInspector(selection.id);
  if (selection.type === "room") { renderRoomInspector(selection.id); editorLockUI.refresh(elements["inspector-content"]); return; }
  if (selection.type === "device") renderDeviceInspector(selection.id);
  if (selection.type === "link") renderLinkInspector(selection.id);
  if (selection.type === "annotation") renderAnnotationInspector(selection.id);
  renderPhotoInspector(selection);
  renderCommentInspector(selection);
  renderDocumentationInspector(selection);
  editorLockUI.refresh(elements["inspector-content"]);
}

function photoURL(photo) {
  return `/api/v1/topologies/${encodeURIComponent(state.topology.id)}/photos/${encodeURIComponent(photo.id)}`;
}

function photosForTarget(target) {
  return (state.topology?.photos || []).filter((photo) => photo.targetKind === target.type && photo.targetId === target.id);
}

function renderPhotoInspector(selection) {
  const photos = photosForTarget(selection);
  const section = document.createElement("section");
  section.className = "inspector-photos";
  section.innerHTML = `
    <div class="section-heading"><h3>FIELD PHOTOS</h3><span>${photos.length} PHOTO${photos.length === 1 ? "" : "S"}</span></div>
    <div class="inspector-photo-grid">
      ${photos.map((photo) => `<button type="button" data-photo-open="${escapeHTML(photo.id)}" title="Open ${escapeHTML(photo.originalName)}"><img src="${photoURL(photo)}" alt="${escapeHTML(photo.caption || photo.originalName)}" loading="lazy"><span>VIEW</span></button>`).join("")}
      ${photos.length ? "" : `<p>No protected photos are attached to this ${escapeHTML(selection.type)}.</p>`}
    </div>
    ${sessionInfo?.role === "guest" ? "<small>Sign in with an account to upload photos.</small>" : `<form class="photo-upload-form">
      <label><span>UPLOAD JPEG / PNG</span><input name="photos" type="file" accept="image/jpeg,image/png,.jpg,.jpeg,.png" multiple required></label>
      <small>Up to 12 photos per upload · 10 MiB each · access follows this map's organization.</small>
      <button class="primary">UPLOAD SELECTED PHOTOS</button>
    </form>`}`;
  section.querySelectorAll("[data-photo-open]").forEach((button) => button.addEventListener("click", () => openPhotoManager(button.dataset.photoOpen)));
  section.querySelector(".photo-upload-form")?.addEventListener("submit", (event) => uploadInspectorPhotos(event, selection).catch(showError));
  elements["inspector-content"].append(section);
}

async function uploadInspectorPhotos(event, selection) {
  event.preventDefault();
  const form = event.currentTarget;
  const files = [...form.elements.photos.files];
  if (!files.length) return;
  const submit = form.querySelector("button[type='submit'], button:not([type])");
  submit.disabled = true;
  try {
    await ownWrite(() => api.uploadPhotos(state.topology.id, selection, files, state.topology.revision));
    autosave.markSaved();
    toast(`${files.length} photo${files.length === 1 ? "" : "s"} uploaded securely`);
  } finally {
    submit.disabled = false;
  }
}

function openPhotoManager(photoID) {
  activePhotoID = photoID;
  renderPhotoManager();
  elements["photo-dialog"].showModal();
}

function renderPhotoManager() {
  let active = (state.topology?.photos || []).find((photo) => photo.id === activePhotoID);
  if (!active) {
    active = (state.topology?.photos || [])[0];
    activePhotoID = active?.id || "";
  }
  if (!active) {
    if (elements["photo-dialog"].open) elements["photo-dialog"].close();
    return;
  }
  const photos = (state.topology.photos || []).filter((photo) =>
    photo.targetKind === active.targetKind && photo.targetId === active.targetId);
  elements["photo-manager-count"].textContent = `${photos.length} PHOTO${photos.length === 1 ? "" : "S"}`;
  elements["photo-manager-list"].innerHTML = photos.map((photo) => `
    <button type="button" data-photo-id="${escapeHTML(photo.id)}" class="${photo.id === active.id ? "is-active" : ""}">
      <img src="${photoURL(photo)}" alt=""><span><b>${escapeHTML(photo.originalName)}</b><small>${escapeHTML(photo.caption || formatPhotoSize(photo.sizeBytes))}</small></span>
    </button>`).join("");
  elements["photo-preview"].src = photoURL(active);
  elements["photo-preview"].classList.remove("is-enlarged");
  elements["photo-preview"].alt = active.caption || active.originalName;
  elements["photo-preview-meta"].textContent = `${active.mediaType.replace("image/", "").toUpperCase()} · ${formatPhotoSize(active.sizeBytes)} · PROTECTED ${active.targetKind.toUpperCase()} ATTACHMENT`;
  elements["photo-details-form"].elements.originalName.value = active.originalName;
  elements["photo-details-form"].elements.caption.value = active.caption || "";
}

async function savePhotoDetails(event) {
  event.preventDefault();
  const photo = (state.topology?.photos || []).find((candidate) => candidate.id === activePhotoID);
  if (!photo) return;
  const data = new FormData(event.currentTarget);
  await ownWrite(() => api.updatePhoto(state.topology.id, photo.id, {
    originalName: String(data.get("originalName")).trim(),
    caption: String(data.get("caption")).trim(),
  }, state.topology.revision));
  autosave.markSaved();
  toast("Photo details updated");
}

async function removeActivePhoto() {
  const photo = (state.topology?.photos || []).find((candidate) => candidate.id === activePhotoID);
  if (!photo || !window.confirm(`Delete ${photo.originalName}? The uploaded file will be removed permanently.`)) return;
  const siblings = photosForTarget({ type: photo.targetKind, id: photo.targetId }).filter((candidate) => candidate.id !== photo.id);
  await ownWrite(async () => {
    const topology = await api.deletePhoto(state.topology.id, photo.id, state.topology.revision);
    activePhotoID = siblings[0]?.id || "";
    return topology;
  });
  autosave.markSaved();
  toast("Photo and protected media file deleted");
}

function formatPhotoSize(bytes) {
  if (!Number.isFinite(bytes) || bytes < 1024) return `${Math.max(0, Number(bytes) || 0)} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MiB`;
}

function renderAnnotationInspector(annotationID) {
  const annotation = (state.topology.annotations || []).find((item) => item.id === annotationID);
  if (!annotation) return;
  const typeLabel = annotation.type === "text" ? "TEXT NOTE" : annotation.type === "arrow" ? "ARROW" : "RECTANGLE";
  elements["inspector-content"].innerHTML = `
    <div class="inspector-title"><p class="eyebrow">CANVAS ANNOTATION</p><h3>${typeLabel}</h3><p>${Math.round(annotation.x1)}, ${Math.round(annotation.y1)} → ${Math.round(annotation.x2)}, ${Math.round(annotation.y2)}</p></div>
    <form id="annotation-inspector-form" class="inspector-form">
      ${annotation.type === "text" ? `<label><span>NOTE TEXT</span><textarea name="text" maxlength="500" rows="4" required>${escapeHTML(annotation.text)}</textarea></label>` : ""}
      <label><span>ANNOTATION COLOR</span><input name="color" type="color" value="${escapeHTML(annotation.color || "#f0b35a")}"></label>
      <p class="annotation-help"><b>SELECTED ON CANVAS</b>Press <kbd>DELETE</kbd> to remove. Press <kbd>ESC</kbd> to leave any drawing tool.</p>
      <div class="inspector-actions"><button class="primary">UPDATE ANNOTATION</button><button id="delete-annotation" type="button" class="danger">DELETE</button></div>
    </form>`;
  document.getElementById("annotation-inspector-form").addEventListener("submit", (event) => {
    event.preventDefault();
    const form = new FormData(event.currentTarget);
    state.commit((topology) => {
      const next = (topology.annotations || []).find((item) => item.id === annotation.id);
      if (!next) return;
      next.color = String(form.get("color"));
      if (next.type === "text") next.text = String(form.get("text")).trim();
    });
    autosave.markDirty();
    toast("Annotation updated");
  });
  document.getElementById("delete-annotation").addEventListener("click", () => deleteAnnotation(annotation));
}

function renderDocumentationInspector(selection) {
  const links = (state.topology.documentationLinks || []).filter((item) =>
    (item.targetKind === selection.type && item.targetId === selection.id)
    || (item.targetKind === "topology" && item.targetId === state.topology.id));
  if (!links.length) return;
  const section = document.createElement("section");
  section.className = "inspector-documents";
  section.innerHTML = `<div class="section-heading"><h3>DOCUMENTATION</h3><span>${links.length} LINK${links.length === 1 ? "" : "S"}</span></div>
    ${links.map((item) => `<a href="${escapeHTML(item.url)}" target="_blank" rel="noopener noreferrer"><span>${escapeHTML(item.label)}</span><b>OPEN ↗</b></a>`).join("")}`;
  elements["inspector-content"].append(section);
}

function renderCommentInspector(selection) {
  const anchor = selectedCommentAnchor(selection);
  if (!anchor) return;
  const threads = commentThreadsForAnchor(state.topology, anchor.kind, anchor.targetId, { includeResolved: true });
  const resolvedCount = threads.filter((thread) => thread.resolved).length;
  const openCount = threads.length - resolvedCount;
  const section = document.createElement("section");
  section.className = "inspector-comments";
  section.innerHTML = `
    <div class="section-heading"><h3>PLAN COMMENTS</h3><span>${openCount} ACTIVE${resolvedCount ? ` · ${resolvedCount} RESOLVED` : ""}</span></div>
    <p class="inspector-comment-persistence"><i aria-hidden="true"></i><span><b>STORED WITH THIS MAP</b>Comments are part of the persistent plan and its JSON backup.</span></p>
    <div class="inspector-comment-list">
      ${threads.length ? threads.map((thread) => `<article class="inspector-comment-thread${thread.resolved ? " is-resolved" : ""}">
        <header><span>${thread.resolved ? "RESOLVED" : "ACTIVE"}</span><time datetime="${escapeHTML(thread.updatedAt || "")}">${escapeHTML(planCommentTimestamp(thread.updatedAt))}</time></header>
        <div>${(thread.messages || []).map((message) => `<p><b>${escapeHTML(message.author)}</b><span>${escapeHTML(message.body)}</span></p>`).join("")}</div>
        <footer><button type="button" data-plan-comment-resolve="${escapeHTML(thread.id)}">${thread.resolved ? "REOPEN" : "RESOLVE"}</button><button type="button" class="danger" data-plan-comment-delete="${escapeHTML(thread.id)}">DELETE</button></footer>
      </article>`).join("") : `<p class="inspector-comment-empty">No comments on this ${escapeHTML(anchor.kind)} yet.</p>`}
    </div>
    <form class="inspector-comment-form">
      <label><span>AUTHOR</span><input name="author" maxlength="80" value="${escapeHTML(commentAuthorName())}" readonly required></label>
      <label><span>NEW COMMENT</span><textarea name="body" maxlength="4000" rows="3" placeholder="Add an operational note to this ${escapeHTML(anchor.kind)}…" required></textarea></label>
      <button class="primary">ADD TO PLAN</button>
    </form>`;
  section.querySelector(".inspector-comment-form").addEventListener("submit", (event) => savePlanComment(event, anchor).catch(showError));
  section.querySelector(".inspector-comment-list").addEventListener("click", (event) => handlePlanCommentAction(event).catch(showError));
  elements["inspector-content"].append(section);
}

function planCommentTimestamp(value) {
  const date = new Date(value);
  if (!value || Number.isNaN(date.valueOf())) return "SAVED IN PLAN";
  return new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" }).format(date);
}

/** Comments are attributed to the signed-in account by the server; show that name. */
function commentAuthorName() {
  if (sessionInfo?.role === "guest") return "Guest";
  return sessionInfo?.username || "Operator";
}

async function savePlanComment(event, anchor) {
  event.preventDefault();
  const form = new FormData(event.currentTarget);
  await ownWrite(() => api.createComment(state.topology.id, {
    anchor,
    author: String(form.get("author")).trim(),
    body: String(form.get("body")).trim(),
  }));
  toast("Comment stored in plan");
}

async function handlePlanCommentAction(event) {
  const resolveID = event.target.closest("[data-plan-comment-resolve]")?.dataset.planCommentResolve;
  const deleteID = event.target.closest("[data-plan-comment-delete]")?.dataset.planCommentDelete;
  if (!resolveID && !deleteID) return;
  const thread = (state.topology.commentThreads || []).find((item) => item.id === (resolveID || deleteID));
  await ownWrite(() => deleteID
    ? api.deleteComment(state.topology.id, deleteID)
    : api.updateComment(state.topology.id, resolveID, { resolved: !thread?.resolved }));
  toast(deleteID ? "Comment removed from plan" : thread?.resolved ? "Comment reopened" : "Comment resolved");
}

/** Offer room assignment and a deliberate exit for equipment already in a room. */
function roomSelectMarkup(roomID = "") {
  return `<label><span>ROOM ASSIGNMENT</span><select name="roomId"><option value="">Unassigned</option>${(state.topology.rooms || []).map(room => `<option value="${escapeHTML(room.id)}" ${room.id === roomID ? "selected" : ""}>${escapeHTML(room.name)}</option>`).join("")}</select></label>${roomID ? '<button id="leave-room" type="button">MOVE OUT OF ROOM</button>' : ""}`;
}

/** Bind an explicit room exit without applying other unsaved inspector edits. */
function bindRoomExit(collection, id) {
  document.getElementById("leave-room")?.addEventListener("click", async () => {
    if (await updateRoomFrom(topology => leaveRoom(topology, collection, id))) {
      canvas.fit();
      toast("Moved out of room · Undo is available");
    }
  });
}

/** Apply the room intent and persist it together, after earlier writes have settled. */
function updateRoomFrom(mutator) {
  const topologyID = state.topology.id;
  return topologyWrites.run(async () => {
    if (state.topology?.id !== topologyID) return false;
    // A queued room action must not save another gesture's uncommitted preview.
    canvas.cancelInteraction();
    if (!requireEdit("all") || !state.commit(mutator)) return false;
    autosave.markDirty();
    const version = autosave.version;
    const topology = await api.replaceTopology(structuredClone(state.topology));
    receiveTopology(topology, { submittedVersion: version, own: true });
    if (version === autosave.version && !pendingPlacements.size) autosave.markSaved();
    queueAnalysis();
    return true;
  }).catch(async error => {
    showError(error);
    if (isRevisionConflict(error) && state.topology?.id === topologyID) {
      try { receiveTopology(await api.getTopology(topologyID)); } catch { /* Keep the recovery draft if refresh also fails. */ }
    }
    return false;
  });
}

function openRoomDialog(point = null) {
  if (!requireEdit("all")) return;
  const viewport = canvas.viewportWorldRect();
  pendingRoomPoint = { x: point?.x ?? viewport.x + 80, y: point?.y ?? viewport.y + 80, topologyID: state.topology.id };
  document.getElementById("room-form").reset();
  document.getElementById("room-dialog").showModal();
}

/** Create and save a room at the dialog's captured point with default equipment spacing. */
async function createRoom(event) {
  event.preventDefault();
  if (!requireEdit("all") || pendingRoomPoint?.topologyID !== state.topology.id) return;
  const form = new FormData(event.currentTarget);
  const room = { id: crypto.randomUUID(), name: String(form.get("name")).trim(), building: String(form.get("building")).trim(),
    floor: String(form.get("floor")).trim(), color: String(form.get("color")),
    positionX: Math.round(pendingRoomPoint.x), positionY: Math.round(pendingRoomPoint.y), width: 1800, height: 1200,
    padding: roomSpacing({}).padding, equipmentGap: roomSpacing({}).gap };
  if (!room.name) return;
  const button = event.currentTarget.querySelector("button.primary");
  if (button.disabled) return;
  button.disabled = true;
  let saved;
  try { saved = await updateRoomFrom(topology => { topology.rooms ||= []; topology.rooms.push(room); }); }
  finally { button.disabled = false; }
  if (!saved) return;
  document.getElementById("room-dialog").close();
  state.select("room", room.id);
  requestAnimationFrame(() => { canvas.resize(); canvas.focusRoom(room.id); });
  toast("Room added · Assign equipment in the inspector");
}

/** Render room metadata, minimum dimensions, and equipment assignments. */
function renderRoomInspector(roomID) {
  const room = state.topology.rooms?.find(item => item.id === roomID);
  if (!room) return;
  const members = roomMembers(state.topology, roomID);
  const collapsed = state.collapsedRoomIDs.has(roomID);
  const spacing = roomSpacing(room);
  /** Render assignment checkboxes, identifying equipment that belongs to another room. */
  const memberRows = (items, collection) => items.map(item => {
    const other = state.topology.rooms?.find(candidate => candidate.id === item.roomId && candidate.id !== roomID);
    return `<label class="check-row"><input type="checkbox" name="${collection}" value="${escapeHTML(item.id)}" ${item.roomId === roomID ? "checked" : ""}><span>${escapeHTML(item.name)}${other ? ` · ${escapeHTML(other.name)}` : ""}</span></label>`;
  }).join("");
  elements["inspector-content"].innerHTML = `
    <div class="inspector-title"><p class="eyebrow">ROOM</p><h3>${escapeHTML(room.name)}</h3><p>${members.racks.length} RACKS · ${members.devices.length} DEVICES</p></div>
    <div class="inspector-actions"><button type="button" id="toggle-room" aria-expanded="${!collapsed}">${collapsed ? "EXPAND ROOM" : "COLLAPSE ROOM"}</button><button type="button" id="focus-room">FIT ROOM</button></div>
    <form id="room-inspector-form" class="inspector-form">
      <label><span>ROOM NAME</span><input name="name" maxlength="120" required value="${escapeHTML(room.name)}"></label>
      <label><span>BUILDING</span><input name="building" maxlength="120" value="${escapeHTML(room.building || "")}"></label>
      <label><span>FLOOR</span><input name="floor" maxlength="120" value="${escapeHTML(room.floor || "")}"></label>
      <label><span>OUTLINE COLOR</span><input name="color" type="color" value="${escapeHTML(room.color)}"></label>
      <div class="room-size-fields"><label><span>MINIMUM WIDTH</span><input name="width" type="number" min="600" max="100000" required value="${room.width}"></label><label><span>MINIMUM HEIGHT</span><input name="height" type="number" min="300" max="100000" required value="${room.height}"></label></div>
      <div class="room-size-fields"><label><span>WALL CLEARANCE</span><input name="padding" type="number" min="10" max="2000" step="10" required value="${spacing.padding}"></label><label><span>AUTO-ARRANGE GAP</span><input name="equipmentGap" type="number" min="90" max="2000" step="10" required value="${spacing.gap}"></label></div>
      <button id="arrange-room" type="button">ARRANGE EQUIPMENT</button>
      <p class="room-help">Arrange puts racks in a row and free devices below, using the spacing above and visible rack faces. Values are canvas units. Other changes apply with Update room.</p>
      <fieldset class="device-metadata-block"><legend>RACKS</legend><div class="checklist">${memberRows(state.topology.racks || [], "racks") || "No racks yet"}</div></fieldset>
      <fieldset class="device-metadata-block"><legend>FREE DEVICES</legend><div class="checklist">${memberRows(state.topology.devices.filter(device => !device.rackId), "devices") || "No free devices"}</div></fieldset>
      <p class="room-help">New equipment snaps into the room. Drag existing members freely: their room assignment and manual positions stay unchanged, and the outline grows to fit. Use Move out of room in the equipment inspector to leave. Mounted devices follow their rack.</p>
      <div class="inspector-actions"><button class="primary">UPDATE ROOM</button><button type="button" id="delete-room" class="danger">REMOVE ROOM</button></div>
      <p class="room-help">Removing the room keeps its equipment and cables. Undo is available.</p>
    </form>`;
  document.getElementById("toggle-room").addEventListener("click", () => state.setRoomCollapsed(roomID, !state.collapsedRoomIDs.has(roomID)));
  document.getElementById("focus-room").addEventListener("click", () => canvas.focusRoom(roomID));
  document.getElementById("arrange-room").addEventListener("click", async () => {
    const form = document.getElementById("room-inspector-form");
    if (!form.reportValidity()) return;
    const spacing = { padding: Number(form.elements.padding.value), equipmentGap: Number(form.elements.equipmentGap.value) };
    const rackWidths = new Map(canvas.rackRectangles().map(box => [box.rack.id, box.width]));
    if (await updateRoomFrom(topology => {
      Object.assign(topology.rooms.find(item => item.id === roomID), spacing);
      arrangeRoom(topology, roomID, rackWidths);
    })) { canvas.focusRoom(roomID); toast("Room equipment arranged · Undo is available"); }
  });
  document.getElementById("delete-room").addEventListener("click", async () => {
    if (!requireEdit("all")) return;
    if (await updateRoomFrom(topology => removeRoom(topology, roomID))) { state.select(null, null); toast("Room removed · Equipment and cables kept · Undo is available"); }
  });
  document.getElementById("room-inspector-form").addEventListener("submit", async event => {
    event.preventDefault();
    if (!requireEdit("all")) return;
    const form = new FormData(event.currentTarget);
    const name = String(form.get("name")).trim();
    if (!name) return;
    if (await updateRoomFrom(topology => {
      Object.assign(topology.rooms.find(item => item.id === roomID), { name, building: String(form.get("building")).trim(), floor: String(form.get("floor")).trim(),
        color: String(form.get("color")), width: Number(form.get("width")), height: Number(form.get("height")),
        padding: Number(form.get("padding")), equipmentGap: Number(form.get("equipmentGap")) });
      for (const collection of ["racks", "devices"]) {
        const selected = new Set(form.getAll(collection));
        for (const item of topology[collection] || []) {
          if (collection === "devices" && item.rackId) continue;
          if (selected.has(item.id)) assignRoom(topology, collection, item.id, roomID);
          else if (item.roomId === roomID) assignRoom(topology, collection, item.id, "");
        }
      }
    })) toast("Room updated");
  });
}

/** Edit rack metadata, room membership and session-local elevation views. */
function renderRackInspector(rackID) {
  const rack = (state.topology.racks || []).find((item) => item.id === rackID);
  if (!rack) return;
  const frontUsed = usedRackUnits(state.topology, rack.id, RackFace.FRONT);
  const rearUsed = usedRackUnits(state.topology, rack.id, RackFace.REAR);
  const face = state.rackFace(rack.id);
  const dualFace = state.isRackDualFace(rack.id);
  const devices = state.topology.devices.filter((device) => device.rackId === rack.id).length;
  elements["inspector-content"].innerHTML = `
    <div class="inspector-title"><p class="eyebrow">RACK ENCLOSURE</p><h3>${escapeHTML(rack.name)}</h3><p>INDEPENDENT FRONT / REAR RAILS · ${rack.heightU}U PER FACE</p></div>
    <div class="metric-grid"><span>FRONT USED<b>${frontUsed}U</b></span><span>FRONT FREE<b>${rack.heightU - frontUsed}U</b></span><span>REAR USED<b>${rearUsed}U</b></span><span>REAR FREE<b>${rack.heightU - rearUsed}U</b></span><span>DEVICES<b>${devices}</b></span><span>VIEWING<b>${face.toUpperCase()}</b></span></div>
    <div class="rack-face-inspector"><span>RACK FACE WORKSPACE</span><div class="radio-row">${[RackFace.FRONT, RackFace.REAR].map((item) => `<label><input type="radio" name="rackViewFace" value="${item}" ${face === item ? "checked" : ""}><span>${item.toUpperCase()}</span></label>`).join("")}</div><button id="toggle-dual-face" type="button" class="secondary" aria-pressed="${dualFace}">${dualFace ? "CLOSE DUAL-FACE EDIT" : "OPEN DUAL-FACE EDIT"}</button><p>Dual-face edit shows both elevations in parallel. Drop a device on the exact front or rear rail, then cable its visible ports normally. This view is local to your session.</p></div>
    <form id="rack-inspector-form" class="inspector-form">
      <label><span>RACK NAME</span><input name="name" maxlength="120" value="${escapeHTML(rack.name)}" required></label>
      ${roomSelectMarkup(rack.roomId)}
      <label><span>RACK HEIGHT</span><input name="heightU" type="number" min="6" max="48" value="${rack.heightU}" required></label>
      <label><span>FRAME COLOR</span><input name="color" type="color" value="${escapeHTML(rack.color)}"></label>
      <div class="inspector-actions"><button class="primary">UPDATE RACK</button><button id="delete-rack" type="button" class="danger">DELETE</button></div>
    </form>`;
  document.getElementById("rack-inspector-form").addEventListener("submit", async (event) => {
    event.preventDefault();
    const form = new FormData(event.currentTarget);
    const next = structuredClone(rack);
    next.name = String(form.get("name"));
    next.heightU = Number(form.get("heightU"));
    next.color = String(form.get("color"));
    if (String(form.get("roomId") || "") !== (rack.roomId || "")) {
      if (!requireEdit("all")) return;
      await updateRoomFrom(topology => {
        Object.assign(topology.racks.find(item => item.id === rackID), next);
        assignRoom(topology, "racks", rackID, String(form.get("roomId") || ""));
      });
      return;
    }
    await updateFrom(() => api.updateRack(state.topology.id, next), true, "Rack updated");
  });
  document.getElementById("delete-rack").addEventListener("click", () => deleteRack(rack));
  bindRoomExit("racks", rackID);
  document.querySelectorAll('input[name="rackViewFace"]').forEach((input) => {
    input.addEventListener("change", () => state.setRackFace(rack.id, input.value));
  });
  document.getElementById("toggle-dual-face").addEventListener("click", () => {
    state.setRackDualFace(rack.id, !state.isRackDualFace(rack.id));
  });
}

/** Apply VLAN checklist colors without generating inline style attributes. */
function applyVLANChecklistColors(container) {
  const colors = new Map(state.topology.vlans.map((vlan) => [String(vlan.id), vlan.colorHex]));
  container.querySelectorAll("[data-vlan-swatch]").forEach((swatch) => {
    swatch.style.setProperty("--vlan-color", colors.get(swatch.dataset.vlanSwatch));
  });
}

/** Edit port metadata while preserving stored non-Ethernet rates and VLAN settings. */
function renderPortInspector(portID) {
  const found = findPort(state.topology, portID);
  if (!found) return;
  const { device, port } = found;
  const physicalOnly = isPhysicalOnlyPort(port);
  const vlanOptions = state.topology.vlans.map((vlan) => `<option value="${vlan.id}" ${vlan.id === port.nativeVlan ? "selected" : ""}>${vlan.id} · ${escapeHTML(vlan.name)}</option>`).join("");
  const checks = state.topology.vlans.map((vlan) => `<label class="check-row"><input type="checkbox" name="allowed" value="${vlan.id}" ${port.allowedVlans.includes(vlan.id) ? "checked" : ""}><i data-vlan-swatch="${vlan.id}"></i><b>${vlan.id}</b><span>${escapeHTML(vlan.name)}</span></label>`).join("");
  elements["inspector-content"].innerHTML = `
    <div class="inspector-title"><p class="eyebrow">PHYSICAL INTERFACE ${port.portIndex}</p><h3>${escapeHTML(device.name)} / ${escapeHTML(port.label)}</h3><p>${escapeHTML(port.type)} · ${port.speedMbps} Mbps ${port.isPoe ? "· PoE" : ""}</p></div>
    <form id="port-inspector-form" class="inspector-form">
      <label><span>PORT LABEL</span><input name="label" maxlength="80" value="${escapeHTML(port.label)}" required></label>
      <label><span>INSTALLED MEDIA / TRANSCEIVER</span><select name="mediaType">${mediaTypeOptions(port.mediaType)}</select></label>
      ${physicalOnly ? "" : `<div><span>SWITCHPORT MODE</span><div class="radio-row">${["Access", "Trunk", "Unconfigured"].map((mode) => `<label><input type="radio" name="mode" value="${mode}" ${port.mode === mode ? "checked" : ""}><span>${mode.toUpperCase()}</span></label>`).join("")}</div></div>
      <label><span>NATIVE / UNTAGGED VLAN</span><select name="nativeVlan">${vlanOptions}</select></label>
      <div><span>TAGGED ALLOWED VLANS</span><div class="checklist">${checks}</div></div>
      <label><span>NEGOTIATED SPEED</span><select name="speedMbps">${[...new Set([port.speedMbps, 100, 1000, 10000, 25000, 100000])].sort((a, b) => a - b).map((speed) => `<option value="${speed}" ${speed === port.speedMbps ? "selected" : ""}>${speed >= 1000 ? `${speed / 1000} Gbps` : `${speed} Mbps`}</option>`).join("")}</select></label>`}
      <label><span>LINK STATUS</span><select name="status"><option value="up" ${port.status === "up" ? "selected" : ""}>UP / ACTIVE</option><option value="down" ${port.status !== "up" ? "selected" : ""}>DOWN</option></select></label>
      <button class="primary">APPLY PORT CONFIG</button>
    </form>`;
  applyVLANChecklistColors(document.getElementById("port-inspector-form"));
  document.getElementById("port-inspector-form").addEventListener("submit", async (event) => {
    event.preventDefault();
    const form = new FormData(event.currentTarget);
    const next = structuredClone(port);
    next.label = String(form.get("label"));
    next.mediaType = String(form.get("mediaType"));
    if (!physicalOnly) {
      next.mode = String(form.get("mode"));
      next.nativeVlan = Number(form.get("nativeVlan"));
      next.allowedVlans = form.getAll("allowed").map(Number).filter((id) => id !== next.nativeVlan);
      next.speedMbps = Number(form.get("speedMbps"));
    }
    next.status = String(form.get("status"));
    await updateFrom(() => api.updatePort(state.topology.id, next), true, "Port configuration applied");
  });
}

/** Render the device record with a separate, session-local hardware panel view. */
function renderDeviceInspector(deviceID) {
  const device = state.topology.devices.find((item) => item.id === deviceID);
  if (!device) return;
  const connected = state.topology.links.filter((link) => link.sourceDeviceId === device.id || link.targetDeviceId === device.id).length;
  const rack = (state.topology.racks || []).find((item) => item.id === device.rackId);
  const rackFace = normalizeRackFace(device.rackFace);
  const physicalProfile = resolveModelFaceplate(device);
  const followsRackFace = Boolean(rack && showsBothRackFaces(device));
  const selectedPanel = state.deviceFaceplateFace(device.id, physicalProfile?.defaultFace);
  const physicalFace = rack ? installedHardwareFace(device, selectedPanel) : selectedPanel;
  const hardwareNotes = [...new Set([...(physicalProfile?.limitations || []), ...(physicalProfile?.catalogDiscrepancies || [])])];
  const physicalPanelMarkup = physicalProfile ? `
    <fieldset class="device-metadata-block hardware-panel-controls"><legend>HARDWARE PANEL</legend>
      ${followsRackFace ? `<p>Hardware follows the rack face${device.rackReversed ? " with reversed installation: rear on FRONT, front on REAR" : ": front on FRONT, rear on REAR"}, and both in DUAL view.</p>` : `<div class="radio-row">${["front", "rear"].map((face) => `<label><input type="radio" name="hardwarePanel" value="${face}" ${physicalFace === face ? "checked" : ""}><span>${face.toUpperCase()}</span></label>`).join("")}</div>
      <p>View this device's front or rear hardware. Connections on the opposite panel stay visible at its connection marker. This view is local to your session.</p>`}
      <p class="hardware-panel-evidence">${physicalProfile.fidelity === "schematic" ? "Schematic layout; hardware options are configurable." : physicalProfile.fidelity === "family" ? "Family layout; hardware options and connector positions may vary." : "Model-specific panel layout."}${/^https:\/\//.test(physicalProfile.source || "") ? ` <a href="${escapeHTML(physicalProfile.source)}" target="_blank" rel="noopener noreferrer">Hardware reference</a>` : ""}</p>
      ${physicalProfile.sku ? `<p>Drawn hardware: ${escapeHTML(physicalProfile.sku)}</p>` : ""}
      ${(device.faceplate?.inventoryRevision || 0) !== (physicalProfile.inventoryRevision || 0) ? `<p>Saved inventory uses a different catalog revision. Existing cable endpoints and custom port names are preserved.</p>` : ""}
      ${hardwareNotes.length ? `<details class="hardware-panel-notes"><summary>Hardware configuration and catalog notes</summary><ul>${hardwareNotes.map((note) => `<li>${escapeHTML(note)}</li>`).join("")}</ul></details>` : ""}
    </fieldset>` : "";
  const location = rack ? `${rack.name} · ${rackFace.toUpperCase()} · U${device.rackUnit}` : `${Math.round(device.positionX)}, ${Math.round(device.positionY)}`;
  const system = switchSystemForDevice(state.topology, device.id);
  const cluster = firewallClusterForDevice(state.topology, device.id);
  const switchSystemMarkup = device.category === "Switch" ? renderSwitchSystemInspector(device, system) : "";
  const firewallClusterMarkup = device.category === "Firewall" ? renderFirewallClusterInspector(device, cluster) : "";
  const rearMappingsMarkup = device.category === "PatchPanel" ? renderPatchPanelRearMappings(device) : "";
  const inventoryLocation = device.location || {};
  const locationRack = inventoryLocation.rack || rack?.name || "";
  const locationRackUnit = inventoryLocation.rackUnit || device.rackUnit || "";
  const spanningTreeMarkup = device.category === "Switch" ? `
      <fieldset class="device-metadata-block"><legend>SPANNING TREE BRIDGE</legend>
        <label><span>BRIDGE PRIORITY</span><select name="stpPriority">${stpPriorityOptions(device.stpPriority)}</select></label>
        <p>Lower priority wins root election. Stack / VSF / MC-LAG peers are simulated as one logical bridge.</p>
      </fieldset>` : "";
  elements["inspector-content"].innerHTML = `
    <div class="inspector-title"><p class="eyebrow">RACK HARDWARE</p><h3>${escapeHTML(device.name)}</h3><p>${escapeHTML(device.category)} · ${escapeHTML(device.model)}</p></div>
    <div class="metric-grid"><span>HEIGHT<b>${device.faceplate.unitsU}U</b></span><span>PORTS<b>${device.ports.length}</b></span><span>PATCHED<b>${connected}</b></span><span>LOCATION<b>${escapeHTML(location)}</b></span></div>
    ${physicalPanelMarkup}
    <form id="device-inspector-form" class="inspector-form">
      ${rack ? `<p>ROOM · ${escapeHTML(state.topology.rooms?.find(room => room.id === rack.roomId)?.name || "Unassigned")} (inherited from rack)</p>` : roomSelectMarkup(device.roomId)}
      <fieldset class="device-metadata-block"><legend>IDENTITY</legend>
        <label><span>DISPLAY NAME</span><input name="name" maxlength="120" value="${escapeHTML(device.name)}" required></label>
        <label><span>MODEL</span><input name="model" maxlength="120" value="${escapeHTML(device.model)}"></label>
        <label><span>HOSTNAME</span><input name="hostname" maxlength="253" value="${escapeHTML(device.hostname || "")}" placeholder="core-sw-01.example.net"></label>
        <label><span>MANAGEMENT IP</span><input name="managementIp" value="${escapeHTML(device.managementIp || "")}" placeholder="192.0.2.10 or 2001:db8::10"></label>
      </fieldset>
      <fieldset class="device-metadata-block"><legend>ASSET RECORD</legend>
        <label><span>SERIAL NUMBER</span><input name="serialNumber" maxlength="120" value="${escapeHTML(device.serialNumber || "")}"></label>
        <label><span>ASSET / INVENTORY TAG</span><input name="assetTag" maxlength="120" value="${escapeHTML(device.assetTag || "")}"></label>
        <label><span>OWNER / RESPONSIBLE TEAM</span><input name="owner" maxlength="120" value="${escapeHTML(device.owner || "")}" placeholder="Network Operations"></label>
      </fieldset>
      <fieldset class="device-metadata-block"><legend>STRUCTURED LOCATION</legend>
        <div class="device-location-grid">
          <label><span>SITE</span><input name="locationSite" maxlength="120" value="${escapeHTML(inventoryLocation.site || "")}"></label>
          <label><span>BUILDING</span><input name="locationBuilding" maxlength="120" value="${escapeHTML(inventoryLocation.building || "")}"></label>
          <label><span>FLOOR</span><input name="locationFloor" maxlength="120" value="${escapeHTML(inventoryLocation.floor || "")}"></label>
          <label><span>ROOM</span><input name="locationRoom" maxlength="120" value="${escapeHTML(inventoryLocation.room || "")}"></label>
          <label><span>RACK</span><input name="locationRack" maxlength="120" value="${escapeHTML(locationRack)}"></label>
          <label><span>U POSITION</span><input name="locationRackUnit" type="number" min="0" max="48" value="${escapeHTML(locationRackUnit)}"></label>
        </div>
      </fieldset>
      <fieldset class="device-metadata-block"><legend>RACK DISPLAY</legend>
        <label><span>VISIBLE FACES</span><select name="rackDisplay">
          <option value="" ${!device.rackDisplay ? "selected" : ""}>Automatic (${device.category === "Server" ? "front and rear" : "mounting face only"})</option>
          <option value="both" ${device.rackDisplay === "both" ? "selected" : ""}>Front and rear</option>
          <option value="mounted" ${device.rackDisplay === "mounted" ? "selected" : ""}>Mounting face only</option>
        </select></label>
        <p>Show matching hardware panels at the same U position in each rack view. Saved with this device.</p>
      </fieldset>
      ${rack ? `<fieldset class="device-metadata-block"><legend>PHYSICAL MOUNTING</legend>
        <div><span>RACK FACE</span><div class="radio-row">${[RackFace.FRONT, RackFace.REAR].map((face) => `<label><input type="radio" name="rackFace" value="${face}" ${rackFace === face ? "checked" : ""}><span>${face.toUpperCase()}</span></label>`).join("")}</div></div>
        <p>Front and rear have independent U-space. Changing face keeps this device at U${device.rackUnit}.</p>
        <label><span>INSTALLATION ORIENTATION</span><select name="rackReversed">
          <option value="normal" ${!device.rackReversed ? "selected" : ""}>Normal</option>
          <option value="reversed" ${device.rackReversed ? "selected" : ""}>Reversed (front / rear swapped)</option>
        </select></label>
        <p>Turn the device around in place. Its rack unit, mounting rails, port identities and cable connections stay the same.</p>
      </fieldset>` : ""}
      ${spanningTreeMarkup}
      <div class="inspector-actions"><button class="primary">UPDATE DEVICE RECORD</button><button id="delete-device" type="button" class="danger">DELETE</button></div>
    </form>
    ${rearMappingsMarkup}
    ${switchSystemMarkup}
    ${firewallClusterMarkup}`;
  document.getElementById("device-inspector-form").addEventListener("submit", async (event) => {
    event.preventDefault();
    const form = new FormData(event.currentTarget);
    const next = structuredClone(device);
    next.name = String(form.get("name"));
    next.model = String(form.get("model"));
    next.hostname = String(form.get("hostname") || "").trim();
    next.managementIp = String(form.get("managementIp") || "").trim();
    next.serialNumber = String(form.get("serialNumber") || "").trim();
    next.assetTag = String(form.get("assetTag") || "").trim();
    next.owner = String(form.get("owner") || "").trim();
    next.location = {
      site: String(form.get("locationSite") || "").trim(),
      building: String(form.get("locationBuilding") || "").trim(),
      floor: String(form.get("locationFloor") || "").trim(),
      room: String(form.get("locationRoom") || "").trim(),
      rack: String(form.get("locationRack") || "").trim(),
      rackUnit: Number(form.get("locationRackUnit") || 0),
    };
    if (device.category === "Switch") next.stpPriority = Number(form.get("stpPriority") || 0);
    if (rack) {
      next.rackFace = String(form.get("rackFace") || RackFace.FRONT);
      next.rackReversed = form.get("rackReversed") === "reversed";
    }
    next.rackDisplay = String(form.get("rackDisplay") || "");
    if (!rack && String(form.get("roomId") || "") !== (device.roomId || "")) {
      if (!requireEdit("all")) return;
      await updateRoomFrom(topology => {
        Object.assign(topology.devices.find(item => item.id === deviceID), next);
        assignRoom(topology, "devices", deviceID, String(form.get("roomId") || ""));
      });
      return;
    }
    await updateFrom(() => api.updateDevice(state.topology.id, next), true, "Device record updated");
  });
  document.getElementById("delete-device").addEventListener("click", () => deleteDevice(device));
  if (!rack) bindRoomExit("devices", deviceID);
  document.querySelectorAll('input[name="hardwarePanel"]').forEach((input) => {
    input.addEventListener("change", () => state.setDeviceFaceplateFace(device.id,
      rack ? installedHardwareFace(device, input.value) : input.value));
  });
  document.querySelectorAll("[data-switch-system-member]").forEach((button) => {
    button.addEventListener("click", () => state.select("device", button.dataset.switchSystemMember));
  });
  document.getElementById("create-switch-system")?.addEventListener("click", () => openSwitchSystemDialog(device));
  document.getElementById("edit-switch-system")?.addEventListener("click", () => openSwitchSystemDialog(device, system));
  document.getElementById("leave-switch-system")?.addEventListener("click", () => removeDeviceFromSwitchSystem(device, system));
  document.getElementById("dissolve-switch-system")?.addEventListener("click", () => dissolveSwitchSystem(system));
  document.querySelectorAll("[data-firewall-cluster-member]").forEach((button) => {
    button.addEventListener("click", () => state.select("device", button.dataset.firewallClusterMember));
  });
  document.getElementById("create-firewall-cluster")?.addEventListener("click", () => openFirewallClusterDialog(device));
  document.getElementById("edit-firewall-cluster")?.addEventListener("click", () => openFirewallClusterDialog(device, cluster));
  document.getElementById("leave-firewall-cluster")?.addEventListener("click", () => removeDeviceFromFirewallCluster(device, cluster));
  document.getElementById("dissolve-firewall-cluster")?.addEventListener("click", () => dissolveFirewallCluster(cluster));
  if (device.category === "PatchPanel") bindPatchPanelRearMappingInspector(device);
}

function renderPatchPanelRearMappings(device) {
  const mappings = state.topology.links
    .filter((link) => isRearPanelLink(link) && (link.sourceDeviceId === device.id || link.targetDeviceId === device.id))
    .map((link) => {
      const panelIsSource = link.sourceDeviceId === device.id;
      const panelPort = findPort(state.topology, panelIsSource ? link.sourcePortId : link.targetPortId);
      const peerPort = findPort(state.topology, panelIsSource ? link.targetPortId : link.sourcePortId);
      return { link, panelPort, peerPort };
    })
    .sort((left, right) => (left.panelPort?.port.portIndex || 0) - (right.panelPort?.port.portIndex || 0));
  const cards = mappings.map(({ link, panelPort, peerPort }) => {
    const channelMode = [RearChannelType.TUBE, RearChannelType.DISCRETE].includes(link.rearChannelType)
      ? link.rearChannelType
      : RearChannelType.INDEPENDENT;
    const channelLabel = channelMode === RearChannelType.TUBE
      ? "TUBE / BÜNDELADER"
      : channelMode === RearChannelType.DISCRETE ? "DISCRETE BUNDLE" : "INDEPENDENT";
    return `
    <article class="panel-rear-link" data-panel-rear-link-id="${escapeHTML(link.id)}">
      <header><span>REAR ${escapeHTML(panelPort?.port.label || "—")} · ${channelLabel}</span><b>${escapeHTML(link.rearChannelName || "INDEPENDENT RUN")}</b></header>
      <div class="panel-rear-link-path">
        <span><i>THIS PANEL</i><b>${escapeHTML(device.name)}</b><em>${escapeHTML(panelPort?.port.label || "—")}</em></span>
        <strong aria-hidden="true">↔</strong>
        <span><i>REMOTE PANEL</i><b>${escapeHTML(peerPort?.device.name || "Unknown panel")}</b><em>${escapeHTML(peerPort?.port.label || "—")}</em></span>
      </div>
      <div class="panel-rear-link-actions"><button type="button" class="secondary" data-open-rear-link>OPEN LINK</button><button type="button" class="secondary" data-edit-rear-link aria-expanded="false">EDIT MAP</button></div>
      <form class="panel-rear-link-edit" hidden>
        <label><span>${escapeHTML(device.name)} · REAR PORT</span><select name="panelPortId">${rearPortOptions(device.id, panelPort?.port.id, link.id)}</select></label>
        <label><span>REMOTE PATCH PANEL</span><select name="peerDeviceId">${rearPanelOptions(device.id, peerPort?.device.id)}</select></label>
        <label><span>REMOTE REAR PORT</span><select name="peerPortId">${rearPortOptions(peerPort?.device.id, peerPort?.port.id, link.id)}</select></label>
        <fieldset class="panel-rear-link-channel"><legend>PHYSICAL GROUPING</legend>
          <label><span>RUN CONSTRUCTION</span><select name="rearChannelType"><option value="independent"${channelMode === RearChannelType.INDEPENDENT ? " selected" : ""}>INDEPENDENT RUN</option><option value="tube"${channelMode === RearChannelType.TUBE ? " selected" : ""}>TUBE / BÜNDELADER</option><option value="discrete"${channelMode === RearChannelType.DISCRETE ? " selected" : ""}>DISCRETE BUNDLE</option></select></label>
          <label data-rear-channel-name><span>CHANNEL NAME</span><input name="rearChannelName" maxlength="120" value="${escapeHTML(link.rearChannelName || "")}" placeholder="Required for grouped runs"></label>
          <input name="rearChannelId" type="hidden" value="${crypto.randomUUID()}">
        </fieldset>
        <p>Changes affect this rear run only. Moving it or changing a shared construction detaches this strand; the other channel members stay grouped.</p>
        <div><button type="button" class="secondary" data-cancel-rear-link>CANCEL</button><button type="submit" class="primary">SAVE REAR MAP</button></div>
      </form>
    </article>`;
  }).join("");
  return `
    <section class="panel-rear-links" aria-label="Rear panel mappings">
      <header><span>REAR TERMINATION MAP</span><b>${mappings.length} ${mappings.length === 1 ? "RUN" : "RUNS"}</b></header>
      ${cards || `<p class="panel-rear-link-empty">No rear mappings terminate on this panel yet. Use Rear Map to create a permanent link.</p>`}
    </section>`;
}

function rearPanelOptions(panelID, selectedID) {
  return patchPanelDevices(state.topology)
    .filter((panel) => panel.id !== panelID)
    .map((panel) => `<option value="${escapeHTML(panel.id)}"${panel.id === selectedID ? " selected" : ""}>${escapeHTML(panel.name)} · ${panel.ports.length} PORTS</option>`)
    .join("");
}

function rearPortOptions(panelID, selectedID, linkID) {
  const topology = { ...state.topology, links: state.topology.links.filter((link) => link.id !== linkID) };
  return availablePatchPanelPorts(topology, panelID).map((port) => {
    const label = `${port.label}${port.rearOccupied ? " · MAPPED" : ""}${port.frontOccupied ? " · FRONT PATCHED" : ""}`;
    return `<option value="${escapeHTML(port.id)}"${port.id === selectedID ? " selected" : ""}${port.rearOccupied ? " disabled" : ""}>${escapeHTML(label)}</option>`;
  }).join("");
}

function bindPatchPanelRearMappingInspector(device) {
  document.querySelectorAll("[data-panel-rear-link-id]").forEach((card) => {
    const linkID = card.dataset.panelRearLinkId;
    const form = card.querySelector(".panel-rear-link-edit");
    const editButton = card.querySelector("[data-edit-rear-link]");
    card.querySelector("[data-open-rear-link]").addEventListener("click", () => state.select("link", linkID));
    editButton.addEventListener("click", () => {
      form.hidden = false;
      card.classList.add("is-editing");
      editButton.setAttribute("aria-expanded", "true");
      syncRearPanelLinkChannelFields(form);
      form.elements.panelPortId.focus();
    });
    card.querySelector("[data-cancel-rear-link]").addEventListener("click", () => {
      form.hidden = true;
      card.classList.remove("is-editing");
      editButton.setAttribute("aria-expanded", "false");
      editButton.focus();
    });
    form.elements.peerDeviceId.addEventListener("change", () => {
      form.elements.peerPortId.innerHTML = rearPortOptions(form.elements.peerDeviceId.value, "", linkID);
    });
    form.elements.rearChannelType.addEventListener("change", () => syncRearPanelLinkChannelFields(form));
    form.addEventListener("submit", (event) => saveRearPanelLinkEdit(event, device, linkID).catch(showError));
  });
}

function syncRearPanelLinkChannelFields(form) {
  const channelName = form.elements.rearChannelName;
  const independent = form.elements.rearChannelType.value === RearChannelType.INDEPENDENT;
  channelName.disabled = independent;
  channelName.closest("[data-rear-channel-name]")?.classList.toggle("is-disabled", independent);
  if (!independent && !channelName.value.trim()) {
    const prefix = form.elements.rearChannelType.value === RearChannelType.TUBE ? "TUBE" : "BUNDLE";
    const portLabel = form.elements.panelPortId.selectedOptions[0]?.textContent?.split(" · ")[0] || "RUN";
    channelName.value = `${prefix} ${portLabel}`;
  }
}

async function saveRearPanelLinkEdit(event, device, linkID) {
  event.preventDefault();
  const data = Object.fromEntries(new FormData(event.currentTarget));
  const updatedLink = planRearPanelLinkUpdate(state.topology, linkID, device.id, data);
  const topology = structuredClone(state.topology);
  const linkIndex = topology.links.findIndex((link) => link.id === linkID);
  if (linkIndex < 0) throw new Error("Rear mapping no longer exists");
  topology.links[linkIndex] = updatedLink;
  await updateFrom(() => api.replaceTopology(topology), true, "Panel rear mapping updated");
}

function stpPriorityOptions(selectedPriority = 0) {
  const priorities = [0, 4096, 8192, 12288, 16384, 20480, 24576, 28672, 32768, 36864, 40960, 45056, 49152, 53248, 57344, 61440];
  return priorities.map((priority) => `<option value="${priority}"${Number(selectedPriority || 0) === priority ? " selected" : ""}>${priority === 0 ? "DEFAULT · 32768" : priority}</option>`).join("");
}

function renderSwitchSystemInspector(device, system) {
  if (!system) {
    return `<section class="switch-system-empty"><b>LOGICAL SWITCH SYSTEM</b>This physical switch is counted independently. Group it with two or more peers as a stack, VSF, MC-LAG, or another logical fabric.<button id="create-switch-system" type="button" class="secondary">MARK AS STACKED / PEERED</button></section>`;
  }
  const members = system.deviceIds.map((memberID, index) => {
    const member = state.topology.devices.find((candidate) => candidate.id === memberID);
    if (!member) return "";
    return `<button type="button" class="switch-system-member${member.id === device.id ? " is-selected" : ""}" data-switch-system-member="${escapeHTML(member.id)}"><i>M${index + 1}</i><span><b>${escapeHTML(member.name)}</b><small>${escapeHTML(member.faceplate?.vendor || "GENERIC")} · ${escapeHTML(member.model)}</small></span><em>${member.id === device.id ? "SELECTED" : "OPEN"}</em></button>`;
  }).join("");
  return `<section class="switch-system-card"><header><span>ONE LOGICAL UNIT<b>${escapeHTML(system.name)}</b></span><em>${escapeHTML(switchSystemModeLabel(system.mode))}</em></header><div class="switch-system-members">${members}</div></section>
    <div class="inspector-actions"><button id="edit-switch-system" type="button" class="secondary">EDIT MEMBERS</button><button id="leave-switch-system" type="button" class="danger">REMOVE THIS MEMBER</button></div>
    <div class="inspector-actions"><button id="dissolve-switch-system" type="button" class="danger">DISSOLVE LOGICAL SYSTEM</button></div>`;
}

function renderFirewallClusterInspector(device, cluster) {
  if (!cluster) {
    return `<section class="switch-system-empty"><b>FIREWALL HA CLUSTER</b>This physical firewall is counted independently. Group it with one or more peers in an active/active or active/passive cluster.<button id="create-firewall-cluster" type="button" class="secondary">CREATE FIREWALL CLUSTER</button></section>`;
  }
  const members = cluster.deviceIds.map((memberID, index) => {
    const member = state.topology.devices.find((candidate) => candidate.id === memberID);
    if (!member) return "";
    const role = firewallClusterRole(cluster, member.id);
    return `<button type="button" class="switch-system-member is-${role.toLowerCase()}${member.id === device.id ? " is-selected" : ""}" data-firewall-cluster-member="${escapeHTML(member.id)}"><i>F${index + 1}</i><span><b>${escapeHTML(member.name)}</b><small>${escapeHTML(member.faceplate?.vendor || "GENERIC")} · ${escapeHTML(member.model)}</small></span><em>${escapeHTML(role)}${member.id === device.id ? " · SELECTED" : ""}</em></button>`;
  }).join("");
  return `<section class="switch-system-card is-firewall-cluster"><header><span>ONE LOGICAL FIREWALL<b>${escapeHTML(cluster.name)}</b></span><em>${escapeHTML(firewallClusterModeLabel(cluster.mode))}</em></header><div class="switch-system-members">${members}</div></section>
    <div class="inspector-actions"><button id="edit-firewall-cluster" type="button" class="secondary">EDIT MEMBERS / ROLES</button><button id="leave-firewall-cluster" type="button" class="danger">REMOVE THIS MEMBER</button></div>
    <div class="inspector-actions"><button id="dissolve-firewall-cluster" type="button" class="danger">DISSOLVE FIREWALL CLUSTER</button></div>`;
}

/** Render physical-only media editing or the existing Ethernet synchronization form. */
function renderLinkInspector(linkID) {
  const link = state.topology.links.find((item) => item.id === linkID);
  if (!link) return;
  const source = findPort(state.topology, link.sourcePortId);
  const target = findPort(state.topology, link.targetPortId);
  if (isRearPanelLink(link)) {
    renderRearPanelLinkInspector(link, source, target);
    return;
  }
  if (isPhysicalOnlyLinkScope(state.topology, link.id)) {
    renderPhysicalLinkInspector(link, source, target);
    return;
  }
  const group = groupForLink(state.topology, link.id);
  const issueCount = state.analysis.issues.filter((issue) => issue.linkId === link.id || (group && issue.groupId === group.id)).length;
  const failoverRole = group?.mode === "Failover" ? (group.primaryLinkId === link.id ? "PRIMARY" : "BACKUP") : "";
  const roleClass = failoverRole ? ` is-${failoverRole.toLowerCase()}` : "";
  const members = group ? describeLinkGroupMembers(state.topology, group, link.id) : [];
  const memberMarkup = members.map((member) => `
    <button type="button" class="link-member-row${member.selected ? " is-selected" : ""}" data-inspector-link-id="${escapeHTML(member.id)}" aria-pressed="${member.selected}">
      <span class="link-member-role">${escapeHTML(member.role)}${member.selected ? " · SELECTED" : ""}</span>
      <span class="link-member-endpoint" title="${escapeHTML(`${member.source.device} / ${member.source.port}`)}"><i>SOURCE</i><b>${escapeHTML(member.source.device)}</b><em>${escapeHTML(member.source.port)}</em></span>
      <strong aria-hidden="true">→</strong>
      <span class="link-member-endpoint" title="${escapeHTML(`${member.target.device} / ${member.target.port}`)}"><i>TARGET</i><b>${escapeHTML(member.target.device)}</b><em>${escapeHTML(member.target.port)}</em></span>
    </button>`).join("");
  const groupMarkup = group ? `
    <div class="link-group-chip${roleClass}"><b>${failoverRole ? `${failoverRole} · ` : ""}${escapeHTML(group.mode)} · ${escapeHTML(group.name)}</b>${group.linkIds.length} PHYSICAL MEMBERS${group.notes ? ` · ${escapeHTML(group.notes)}` : ""}</div>
    <section class="link-member-panel" aria-label="Physical link group members">
      <div class="link-member-heading"><span>PHYSICAL MEMBER PATHS</span><b>${members.length}</b></div>
      <div class="link-member-list">${memberMarkup}</div>
    </section>` : "";
  const configuration = defaultLinkConfiguration(state.topology, link, source?.port, target?.port);
  const configurationLinks = linkConfigurationScope(state.topology, link.id);
  const synchronized = isLinkConfigurationScopeSynchronized(state.topology, link.id, configuration);
  const configurationTargets = group ? `
    <section class="link-configuration-targets" aria-label="Link group VLAN configuration targets">
      <div class="link-configuration-target-heading"><span>CONFIGURATION TARGETS</span><b>${members.length} CABLES · ${members.length * 2} PORTS</b></div>
      ${members.map((member) => `<div class="link-configuration-target${member.selected ? " is-selected" : ""}">
        <span class="link-configuration-target-role">${escapeHTML(member.role)}${member.selected ? " · SELECTED" : ""}</span>
        <span title="${escapeHTML(`${member.source.device} / ${member.source.port}`)}"><i>SOURCE</i><b>${escapeHTML(member.source.device)}</b><em>${escapeHTML(member.source.port)}</em></span>
        <strong aria-hidden="true">→</strong>
        <span title="${escapeHTML(`${member.target.device} / ${member.target.port}`)}"><i>TARGET</i><b>${escapeHTML(member.target.device)}</b><em>${escapeHTML(member.target.port)}</em></span>
      </div>`).join("")}
    </section>` : `<div class="link-endpoints"><span><i>SOURCE</i><b>${escapeHTML(source?.device.name || "Unknown")}</b><em>${escapeHTML(source?.port.label || "—")}</em></span><strong>→</strong><span><i>TARGET</i><b>${escapeHTML(target?.device.name || "Unknown")}</b><em>${escapeHTML(target?.port.label || "—")}</em></span></div>`;
  const syncTitle = group ? "ATOMIC LINK-GROUP SYNC" : "ATOMIC PORT SYNC";
  const syncDescription = group
    ? `All ${configurationLinks.length} cables and every physical endpoint interface in this saved group are validated and saved together.`
    : "The cable and both physical endpoint interfaces are validated and saved together.";
  const applyLabel = group ? `APPLY TO ${configurationLinks.length} CABLES + ALL PORTS` : "APPLY TO CABLE + BOTH PORTS";
  const vlanOptions = state.topology.vlans.map((vlan) => `<option value="${vlan.id}" ${vlan.id === configuration.nativeVlan ? "selected" : ""}>${vlan.id} · ${escapeHTML(vlan.name)}</option>`).join("");
  const checks = state.topology.vlans.map((vlan) => `<label class="check-row"><input type="checkbox" name="allowed" value="${vlan.id}" ${configuration.allowedVlans.includes(vlan.id) ? "checked" : ""}><i data-vlan-swatch="${vlan.id}"></i><b>${vlan.id}</b><span>${escapeHTML(vlan.name)}</span></label>`).join("");
  elements["inspector-content"].innerHTML = `
    <div class="inspector-title"><p class="eyebrow">PHYSICAL PATCH</p><h3>${escapeHTML(link.cableType)}</h3><p>${escapeHTML(source?.device.name || "Unknown")} → ${escapeHTML(target?.device.name || "Unknown")}</p></div>
    <div class="metric-grid"><span>SOURCE<b>${escapeHTML(source?.port.label || "—")}</b></span><span>TARGET<b>${escapeHTML(target?.port.label || "—")}</b></span><span>PRIMARY VLAN<b>${link.primaryVlan || 1}</b></span><span>RULE ALERTS<b>${issueCount}</b></span></div>
    ${groupMarkup}
    <form id="link-configuration-form" class="inspector-form link-configuration-form">
      <div class="link-configuration-heading"><span>END-TO-END VLAN PROFILE</span><b class="link-sync-state ${synchronized ? "is-synced" : "is-warning"}">${synchronized ? "SYNCHRONIZED" : "MISMATCH DETECTED"}</b></div>
      ${configurationTargets}
      <label><span>PHYSICAL CABLE MEDIA</span><select name="cableType">${mediaTypeOptions(link.cableType)}</select></label>
      <div><span>SWITCHPORT MODE</span><div class="radio-row">${["Access", "Trunk", "Hybrid"].map((mode) => `<label><input type="radio" name="mode" value="${mode}" ${configuration.mode === mode ? "checked" : ""}><span>${mode.toUpperCase()}</span></label>`).join("")}</div></div>
      <label><span>NATIVE / UNTAGGED VLAN</span><select name="nativeVlan">${vlanOptions}</select></label>
      <div id="link-tagged-vlans"><span>TAGGED ALLOWED VLANS</span><div class="checklist">${checks}</div></div>
      <p class="link-sync-note"><b>${syncTitle}</b>${syncDescription}</p>
      <button class="primary">${applyLabel}</button>
    </form>
    <div class="inspector-actions"><button id="reverse-link-direction" type="button" class="secondary" aria-label="Reverse link direction by swapping source and target">REVERSE LINK DIRECTION</button></div>
    ${group ? `<div class="inspector-actions"><button id="edit-link-group" class="secondary">EDIT GROUP</button><button id="leave-link-group" class="danger">REMOVE FROM GROUP</button></div>` : ""}
    <div class="inspector-actions"><button id="focus-link" class="secondary">FOCUS PATH</button><button id="delete-link" class="danger">UNPATCH</button></div>`;
  const form = document.getElementById("link-configuration-form");
  applyVLANChecklistColors(form);
  const toggleTaggedVLANs = () => {
    const accessMode = form.elements.mode.value === "Access";
    document.getElementById("link-tagged-vlans").hidden = accessMode;
    form.querySelectorAll('input[name="allowed"]').forEach((input) => { input.disabled = accessMode; });
  };
  form.querySelectorAll('input[name="mode"]').forEach((input) => input.addEventListener("change", toggleTaggedVLANs));
  toggleTaggedVLANs();
  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    const data = new FormData(event.currentTarget);
    const next = normalizeLinkConfiguration({
      mode: String(data.get("mode")),
      nativeVlan: Number(data.get("nativeVlan")),
      allowedVlans: data.getAll("allowed").map(Number),
    });
    next.cableType = String(data.get("cableType"));
    const successMessage = group
      ? `${configurationLinks.length} cables and all link-group ports synchronized`
      : "Cable and endpoint VLANs synchronized";
    await updateFrom(() => api.configureLink(state.topology.id, link.id, next), true, successMessage);
  });
  document.getElementById("reverse-link-direction").addEventListener("click", () => {
    updateFrom(() => api.setLinkDirection(state.topology.id, link.id, link.targetPortId), true, "Link source and target swapped");
  });
  document.getElementById("focus-link").addEventListener("click", () => state.setTrace([link.id]));
  document.getElementById("delete-link").addEventListener("click", () => deleteLink(link));
  document.querySelectorAll("[data-inspector-link-id]").forEach((button) => {
    button.addEventListener("click", () => state.select("link", button.dataset.inspectorLinkId));
  });
  if (group) {
    document.getElementById("edit-link-group").addEventListener("click", () => {
      const peer = state.topology.links.find((candidate) => candidate.id !== link.id && group.linkIds.includes(candidate.id));
      if (peer) openLinkGroupDialog(link, peer);
    });
    document.getElementById("leave-link-group").addEventListener("click", () => removeLinkFromGroup(link, group));
  }
}

/** Change only this cable's media without applying Ethernet settings to either endpoint. */
function renderPhysicalLinkInspector(link, source, target) {
  elements["inspector-content"].innerHTML = `
    <div class="inspector-title"><p class="eyebrow">PHYSICAL PATCH</p><h3>${escapeHTML(link.cableType)}</h3><p>${escapeHTML(source?.device.name || "Unknown")} → ${escapeHTML(target?.device.name || "Unknown")}</p></div>
    <div class="metric-grid"><span>SOURCE<b>${escapeHTML(source?.port.label || "—")}</b></span><span>TARGET<b>${escapeHTML(target?.port.label || "—")}</b></span></div>
    <form id="link-media-form" class="inspector-form">
      <label><span>PHYSICAL CABLE MEDIA</span><select name="cableType">${mediaTypeOptions(link.cableType)}</select></label>
      <button class="primary">APPLY CABLE MEDIA</button>
    </form>
    <div class="inspector-actions"><button id="reverse-link-direction" type="button" class="secondary" aria-label="Reverse link direction by swapping source and target">REVERSE LINK DIRECTION</button></div>
    <div class="inspector-actions"><button id="focus-link" class="secondary">FOCUS PATH</button><button id="delete-link" class="danger">UNPATCH</button></div>`;
  document.getElementById("link-media-form").addEventListener("submit", async event => {
    event.preventDefault();
    const media = String(new FormData(event.currentTarget).get("cableType"));
    await updateFrom(() => api.updateLinkMedia(state.topology.id, link.id, media), true, "Cable media updated");
  });
  document.getElementById("reverse-link-direction").addEventListener("click", () => {
    updateFrom(() => api.setLinkDirection(state.topology.id, link.id, link.targetPortId), true, "Link source and target swapped");
  });
  document.getElementById("focus-link").addEventListener("click", () => state.setTrace([link.id]));
  document.getElementById("delete-link").addEventListener("click", () => deleteLink(link));
}

function renderRearPanelLinkInspector(link, source, target) {
  const channelType = link.rearChannelType === "tube" ? "TUBE / BÜNDELADER" : link.rearChannelType === "discrete" ? "DISCRETE BUNDLE" : "INDEPENDENT RUN";
  const channelMemberCount = link.rearChannelId
    ? state.topology.links.filter((candidate) => candidate.rearChannelId === link.rearChannelId).length
    : 1;
  elements["inspector-content"].innerHTML = `
    <div class="inspector-title"><p class="eyebrow">PASSIVE REAR TERMINATION</p><h3>${escapeHTML(link.cableType)}</h3><p>${escapeHTML(source?.device.name || "Unknown")} ↔ ${escapeHTML(target?.device.name || "Unknown")}</p></div>
    <div class="metric-grid"><span>SOURCE BACKPORT<b>${escapeHTML(source?.port.label || "—")}</b></span><span>TARGET BACKPORT<b>${escapeHTML(target?.port.label || "—")}</b></span><span>CHANNEL<b>${escapeHTML(link.rearChannelName || "INDEPENDENT")}</b></span><span>CONSTRUCTION<b>${channelType}</b></span><span>STRANDS<b>${channelMemberCount}</b></span><span>TERMINATION<b>REAR</b></span><span>FRONT JACKS<b>AVAILABLE SEPARATELY</b></span></div>
    <section class="rear-map-inspector">
      <header><span>PERMANENT LINK</span><b>${link.rearChannelType === "tube" ? "ONE TUBE · PANEL-END FAN-OUT" : "FRONT JACKS REMAIN CABLEABLE"}</b></header>
      <div><span><i>SOURCE · REAR</i><b>${escapeHTML(source?.device.name || "Unknown panel")}</b><em>${escapeHTML(source?.port.label || "—")}</em></span><strong>→</strong><span><i>TARGET · REAR</i><b>${escapeHTML(target?.device.name || "Unknown panel")}</b><em>${escapeHTML(target?.port.label || "—")}</em></span></div>
      <p>${escapeHTML(link.notes || "Panel backports are mapped one-to-one.")}</p>
    </section>
    <div class="inspector-actions"><button id="reverse-link-direction" type="button" class="secondary" aria-label="Reverse rear link direction by swapping source and target">REVERSE LINK DIRECTION</button></div>
    <div class="inspector-actions"><button id="focus-link" class="secondary">FOCUS REAR RUN</button><button id="delete-link" class="danger">REMOVE REAR MAP</button></div>`;
  document.getElementById("reverse-link-direction").addEventListener("click", () => {
    updateFrom(() => api.setLinkDirection(state.topology.id, link.id, link.targetPortId), true, "Rear link source and target swapped");
  });
  document.getElementById("focus-link").addEventListener("click", () => state.setTrace([link.id]));
  document.getElementById("delete-link").addEventListener("click", () => deleteLink(link));
}

/** Connect workspace actions, creation dialogs and keyboard-accessible context menus. */
function bindControls() {
  document.getElementById("inventory-search").addEventListener("input", renderNavigator);
  document.getElementById("duplicate-topology-button").addEventListener("click", openDuplicateTopologyDialog);
  document.getElementById("about-button").addEventListener("click", async () => {
    elements["account-menu"].open = false;
    try {
      const { showDiagnostics } = await import("./diagnostics.js");
      await showDiagnostics(api, { topology: state.topology, connection: document.getElementById("connection-status").dataset.state,
        graphics: elements["graphics-quality"].value, editMode: editLock.mode, dirty: autosave.isDirty, storageAvailable: Boolean(drafts && !drafts.storageError) });
    } catch (error) { showError(error); }
  });
  document.getElementById("pdf-tiled-button").addEventListener("click", () => {
    elements["export-menu"].open = false;
    document.getElementById("pdf-options-status").textContent = "";
    document.getElementById("pdf-options-dialog").showModal();
  });
  document.getElementById("pdf-options-form").addEventListener("submit", async (event) => {
    event.preventDefault();
    const form = event.currentTarget;
    const button = form.querySelector('[type="submit"]');
    const status = document.getElementById("pdf-options-status");
    const dialog = document.getElementById("pdf-options-dialog");
    const controller = new AbortController();
    const cancel = () => controller.abort();
    dialog.addEventListener("close", cancel);
    button.disabled = true;
    try {
      const { exportTiledPDF } = await import("./pdf-tiles.js");
      const count = await exportTiledPDF(state.topology, canvas, Number(form.elements.scale.value), (message) => { status.textContent = message; }, controller.signal);
      status.textContent = `Exported ${count} pages.`;
    } catch (error) { status.textContent = controller.signal.aborted ? "Export cancelled." : error.message; }
    finally { button.disabled = false; dialog.removeEventListener("close", cancel); }
  });
  elements["topology-select"].addEventListener("change", (event) => loadTopology(event.target.value).catch(showError));
  document.getElementById("add-topology-button").addEventListener("click", openTopologyDialog);
  elements["edit-topology-button"].addEventListener("click", openEditTopologyDialog);
  elements["topology-form"].elements.organizationId.addEventListener("change", (event) => refreshTopologyScopeOptions(event.target.value));
  elements["topology-form"].addEventListener("submit", (event) => submitTopologyDialog(event).catch(showError));
  elements["delete-topology-button"].addEventListener("click", () => deleteTopology().catch(showError));
  elements["graphics-quality"].addEventListener("change", (event) => {
    const mode = normalizeGraphicsMode(event.target.value);
    canvas.setGraphicsMode(mode);
    try {
      localStorage.setItem(GRAPHICS_STORAGE_KEY, mode);
    } catch {
      // Storage can be unavailable in private or embedded browsing contexts.
    }
    renderGraphicsQuality();
  });
  elements["navigation-mode"].addEventListener("change", (event) => {
    const mode = normalizeNavigationMode(event.target.value);
    canvas.setNavigationMode(mode);
    try {
      localStorage.setItem(NAVIGATION_STORAGE_KEY, mode);
    } catch {
      // Storage can be unavailable in private or embedded browsing contexts.
    }
    renderNavigationInput();
  });
  document.getElementById("fit-button").addEventListener("click", () => canvas.fit());
  elements["dual-face-all-button"].addEventListener("click", () => {
    const rackIDs = (state.topology?.racks || []).map((rack) => rack.id);
    const allExpanded = rackIDs.length > 0 && rackIDs.every((rackID) => state.isRackDualFace(rackID));
    const expanding = !allExpanded;
    state.setAllRacksDualFace(expanding);
    requestAnimationFrame(() => canvas.fit());
    toast(expanding
      ? `Dual-face edit opened for ${rackIDs.length} rack${rackIDs.length === 1 ? "" : "s"}`
      : "Dual-face edit closed");
  });
  document.getElementById("navigator-toggle").addEventListener("click", toggleNavigator);
  document.querySelectorAll("[data-canvas-tool]").forEach((button) => button.addEventListener("click", () => selectCanvasTool(button.dataset.canvasTool)));
  document.getElementById("add-rack-button").addEventListener("click", () => openRackDialog());
  document.getElementById("add-rack-here-button").addEventListener("click", () => {
    const target = deviceContextTarget;
    document.getElementById("device-context-menu").hidePopover();
    if (target && !target.rackId) openRackDialog(target);
  });
  document.getElementById("add-room-button").addEventListener("click", () => openRoomDialog());
  document.getElementById("room-form").addEventListener("submit", createRoom);
  document.getElementById("add-room-here-button").addEventListener("click", () => {
    const target = deviceContextTarget;
    document.getElementById("device-context-menu").hidePopover();
    if (target?.topologyID === state.topology.id && !target.rackId) openRoomDialog(target);
  });
  document.getElementById("add-device-button").addEventListener("click", () => openDeviceDialog().catch(showError));
  document.getElementById("add-server-button").addEventListener("click", openStaticServerDialog);
  document.getElementById("add-patch-panel-button").addEventListener("click", () => openPatchPanelDialog().catch(showError));
  document.getElementById("patch-panel-map-button").addEventListener("click", openPatchPanelMapDialog);
  document.getElementById("vlan-button").addEventListener("click", () => elements["vlan-modal"].showModal());
  document.getElementById("trace-button").addEventListener("click", () => elements["trace-dialog"].showModal());
  document.getElementById("resources-button").addEventListener("click", () => openResources().catch(showError));
  elements["organization-scope-toggle"].addEventListener("click", toggleOrganizationScopeList);
  elements["organization-scope-list"].addEventListener("click", (event) => {
    const button = event.target.closest("[data-organization-scope]");
    if (button instanceof HTMLButtonElement) selectOrganizationScope(button.dataset.organizationScope).catch(showError);
  });
  elements["manage-users-button"].addEventListener("click", () => openAdministration("users").catch(showError));
  elements["manage-organizations-button"].addEventListener("click", () => openAdministration("organizations").catch(showError));
  document.getElementById("logout-button").addEventListener("click", () => logout().catch(showError));
  document.getElementById("api-tokens-button").addEventListener("click", () => {
    elements["account-menu"].open = false;
    import("./api-tokens.js").then(({ showAPITokens }) => showAPITokens(api, showError)).catch(showError);
  });
  document.getElementById("undo-button").addEventListener("click", () => undo());
  document.getElementById("redo-button").addEventListener("click", () => redo());
  document.getElementById("save-now-button").addEventListener("click", () => saveNow().catch(showError));
  elements["autosave-enabled"].addEventListener("change", configureAutosave);
  elements["autosave-interval"].addEventListener("change", configureAutosave);
  document.getElementById("png-button").addEventListener("click", () => runLazyExport("exportPNG", state.topology, canvas).catch(showError));
  document.getElementById("svg-button").addEventListener("click", () => runLazyExport("exportSVG", state.topology, canvas).catch(showError));
  document.getElementById("pdf-button").addEventListener("click", () => runLazyExport("exportPDF", state.topology, canvas).catch(showError));
  document.getElementById("html-button").addEventListener("click", () => runLazyExport("exportHTML", state.topology, canvas).catch(showError));
  document.getElementById("configuration-button").addEventListener("click", () => runLazyExport("exportConfiguration", state.topology).catch(showError));
  document.getElementById("json-button").addEventListener("click", () => runLazyExport("exportJSON", state.topology).catch(showError));
  document.getElementById("import-button").addEventListener("click", () => {
    closeExportMenu();
    elements["import-file"].click();
  });
	document.getElementById("catalog-import-button").addEventListener("click", () => elements["catalog-file"].click());
  elements["import-file"].addEventListener("change", importBackup);
	elements["catalog-file"].addEventListener("change", importCatalog);
  document.querySelectorAll("[data-close]").forEach((button) => button.addEventListener("click", () => document.getElementById(button.dataset.close).close()));
  elements["device-form"].addEventListener("submit", (event) => installDevice(event).catch(showError));
  elements["device-dialog"].addEventListener("close", () => { pendingDeviceTarget = null; });
  const deviceMenu = document.getElementById("device-context-menu");
  document.getElementById("add-device-here-button").addEventListener("click", () => {
    const target = deviceContextTarget;
    deviceMenu.hidePopover();
    if (target) openDeviceDialog(target).catch(showError);
  });
  deviceMenu.addEventListener("keydown", (event) => {
    if (event.key !== "Escape") return;
    event.preventDefault();
    deviceMenu.hidePopover();
    canvas.canvas.focus();
  });
  // Firefox emits contextmenu before pointerup, which immediately dismisses an auto popover.
  document.addEventListener("pointerdown", (event) => {
    if (!deviceMenu.contains(event.target)) deviceMenu.hidePopover();
  });
  elements["rack-form"].addEventListener("submit", installRack);
  elements["rack-dialog"].addEventListener("close", () => { pendingRackTarget = null; });
  const rackColorSource = document.getElementById("rack-color-source");
  const rackColorInput = elements["rack-form"].elements.namedItem("color");
  rackColorSource.addEventListener("change", () => {
    if (rackColorSource.value) rackColorInput.value = rackColorSource.value;
  });
  rackColorInput.addEventListener("input", () => { rackColorSource.value = ""; });
  elements["static-server-form"].addEventListener("submit", installStaticServer);
  elements["static-server-form"].elements.units.addEventListener("change", renderServerCardBuilder);
  elements["static-server-form"].elements.color.addEventListener("input", renderServerBackPreview);
  document.getElementById("add-server-card").addEventListener("click", addServerCard);
  elements["server-card-list"].addEventListener("click", handleServerCardClick);
  elements["server-card-list"].addEventListener("change", handleServerCardChange);
  elements["server-card-list"].addEventListener("input", handleServerCardInput);
  elements["patch-panel-form"].addEventListener("submit", installPatchPanel);
  elements["patch-panel-form"].elements.model.addEventListener("change", updatePatchPanelProfile);
  elements["patch-panel-form"].elements.color.addEventListener("input", renderPatchPanelMiniature);
  elements["patch-panel-map-form"].addEventListener("submit", createPatchPanelMapping);
  elements["patch-panel-map-form"].addEventListener("input", renderPatchPanelMappingPreview);
  elements["patch-panel-map-form"].addEventListener("change", renderPatchPanelMappingPreview);
  elements["annotation-form"].addEventListener("submit", saveTextAnnotation);
  elements["documentation-form"].addEventListener("submit", (event) => saveDocumentationLink(event).catch(showError));
  elements["share-form"].addEventListener("submit", (event) => saveShare(event).catch(showError));
  elements["documentation-list"].addEventListener("click", (event) => handleDocumentationAction(event).catch(showError));
  elements["share-list"].addEventListener("click", (event) => handleShareAction(event).catch(showError));
  elements["photo-details-form"].addEventListener("submit", (event) => savePhotoDetails(event).catch(showError));
  elements["delete-photo-button"].addEventListener("click", () => removeActivePhoto().catch(showError));
  elements["photo-manager-list"].addEventListener("click", (event) => {
    const button = event.target.closest("[data-photo-id]");
    if (!button) return;
    activePhotoID = button.dataset.photoId;
    renderPhotoManager();
  });
  elements["photo-preview"].addEventListener("click", () => elements["photo-preview"].classList.toggle("is-enlarged"));
  elements["vlan-form"].addEventListener("submit", saveVLAN);
  elements["trace-form"].addEventListener("submit", tracePath);
  elements["link-group-form"].addEventListener("submit", saveLinkGroup);
  elements["repatch-form"].addEventListener("submit", (event) => {
    event.preventDefault();
    const pending = pendingRepatch;
    elements["repatch-dialog"].close();
    if (pending) saveCableRepatch(pending.plan, pending.snapshot);
  });
  elements["repatch-dialog"].addEventListener("close", () => {
    pendingRepatch = null;
    document.getElementById("diagram-canvas").focus({ preventScroll: true });
  });
  elements["rack-placement-form"].addEventListener("submit", (event) => {
    event.preventDefault();
    const pending = pendingRackPlacement;
    pendingRackPlacement = null;
    elements["rack-placement-dialog"].close();
    if (!pending || !requireEdit("all")) return;
    updateFrom(() => {
      if (state.topology?.id !== pending.snapshot.id || state.topology?.revision !== pending.snapshot.revision) {
        throw new Error("The map changed. Drop the device again to review the occupied range.");
      }
      return api.replaceTopology(applyPlacements(state.topology, pending.plan.changes, { checkConflicts: true }));
    }, true, "Rack placement updated");
  });
  elements["rack-placement-dialog"].addEventListener("close", () => {
    pendingRackPlacement = null;
    document.getElementById("diagram-canvas").focus({ preventScroll: true });
  });
  elements["link-group-form"].querySelectorAll('input[name="mode"]').forEach((input) => input.addEventListener("change", toggleFailoverPrimary));
  elements["switch-system-form"].addEventListener("submit", saveSwitchSystem);
  elements["firewall-cluster-form"].addEventListener("submit", saveFirewallCluster);
  elements["firewall-cluster-form"].elements.mode.addEventListener("change", refreshFirewallClusterForm);
  window.addEventListener("keydown", keyboardShortcuts);
}

function renderAccountSession() {
  const principal = sessionInfo || {};
  const username = principal.username || "Operator";
  elements["account-name"].textContent = username;
  elements["account-role"].textContent = principal.role || "session";
  elements["account-avatar"].textContent = username.slice(0, 1).toUpperCase();
  elements["manage-users-button"].hidden = principal.role !== "admin";
  document.getElementById("api-tokens-button").hidden = principal.role === "guest";
  elements["manage-organizations-button"].hidden = principal.role !== "admin";
  const options = organizationScopeOptions(principal);
  const canCreateMap = principal.role === "guest" || selectableOrganizations(principal).length > 0;
  const addMapButton = document.getElementById("add-topology-button");
  addMapButton.disabled = !canCreateMap;
  addMapButton.title = canCreateMap ? "Create another map" : "An administrator must assign organization access first";
  const active = options.find(({ id }) => id === activeOrganizationScope);
  elements["account-scope"].textContent = active?.name?.toUpperCase()
    || (principal.role === "guest" ? "GUEST WORKSPACE" : "NO ORGANIZATION ACCESS");
  elements["organization-scope-toggle"].hidden = options.length <= 1;
  elements["organization-scope-list"].replaceChildren(...options.map((scope) => {
    const button = document.createElement("button");
    button.type = "button";
    button.dataset.organizationScope = scope.id;
    button.setAttribute("role", "option");
    button.setAttribute("aria-selected", String(scope.id === activeOrganizationScope));
    const name = document.createElement("b");
    name.textContent = scope.name;
    const detail = document.createElement("small");
    detail.textContent = scope.isAll ? "VIEW EVERY PERMITTED MAP" : scope.isDefault ? "PROTECTED DEFAULT" : "ORGANIZATION MAPS";
    button.append(name, detail);
    return button;
  }));
  if (options.length <= 1) closeOrganizationScopeList();
}

function toggleOrganizationScopeList() {
  const list = elements["organization-scope-list"];
  const opening = list.hidden;
  list.hidden = !opening;
  elements["organization-scope-toggle"].setAttribute("aria-expanded", String(opening));
  if (opening) requestAnimationFrame(() => list.querySelector('[aria-selected="true"]')?.focus());
}

function closeOrganizationScopeList() {
  elements["organization-scope-list"].hidden = true;
  elements["organization-scope-toggle"].setAttribute("aria-expanded", "false");
}

async function logout() {
  if (!await canLeaveMap()) return;
  await api.logout();
  api.setCSRFToken("");
  window.location.assign("/login");
}

async function openAdministration(section) {
  if (sessionInfo?.role !== "admin") return;
  if (!await canLeaveMap()) return;
  window.location.assign(`/admin.html#${section}`);
}

/** Toggle the navigator while keeping its reopen control and focus state accessible. */
function toggleNavigator() {
  const collapsed = elements.workspace.classList.toggle("navigator-collapsed");
  const button = document.getElementById("navigator-toggle");
  button.setAttribute("aria-expanded", String(!collapsed));
  button.title = collapsed ? "Open navigator" : "Collapse navigator";
  button.setAttribute("aria-label", button.title);
  document.getElementById("topology-navigator").inert = collapsed;
  requestAnimationFrame(() => canvas.resize());
}

function selectCanvasTool(tool) {
  if (tool !== "select" && !requireEdit("all")) return;
  canvas.setTool(nextCanvasTool(canvas.activeTool, tool));
}

function renderCanvasToolState(tool) {
  document.querySelectorAll("[data-canvas-tool]").forEach((button) => {
    const active = button.dataset.canvasTool === tool;
    button.classList.toggle("is-active", active);
    button.setAttribute("aria-pressed", String(active));
  });
}

function configureAutosave() {
  autosave.configure({ enabled: elements["autosave-enabled"].checked, intervalSeconds: Number(elements["autosave-interval"].value) });
  toast(autosave.settings.enabled ? `Autosave enabled every ${autosave.settings.intervalSeconds} seconds` : "Autosave disabled");
}

async function saveNow() {
  if (!state.topology) return false;
  const recoveryCount = drafts?.recoveries.length || 0;
  const saved = await autosave.flush("manual");
  if (!saved) {
    toast("Save deferred until the drag completes");
    return false;
  }
  if ((drafts?.recoveries.length || 0) > recoveryCount) {
    elements["autosave-menu"].open = true;
    toast("Newer local changes were preserved as a recovery copy. Review them before leaving.");
    return false;
  }
  elements["autosave-menu"].open = false;
  toast("Topology saved");
  return !autosave.isDirty;
}

async function saveTopologySnapshot(submittedVersion) {
  if (!state.topology || canvas.drag || canvas.rackDrag || canvas.roomDrag || pendingPlacements.size) return false;
  const topologyID = state.topology.id;
  try {
    const topology = await api.replaceTopology(structuredClone(state.topology));
    receiveTopology(topology, { submittedVersion, own: true });
    return !pendingPlacements.size && !canvas.drag && !canvas.rackDrag && !canvas.roomDrag;
  } catch (error) {
    if (isRevisionConflict(error)) {
      receiveTopology(await api.getTopology(topologyID));
      notifications.push("SAVE CONFLICT · Loaded the newer shared revision", "error");
    }
    throw error;
  }
}

function createAnnotation(input) {
  if (!requireEdit("all")) return;
  state.commit((topology) => {
    topology.annotations ||= [];
    topology.annotations.push({
      id: crypto.randomUUID(), type: input.type,
      x1: Math.round(input.x1), y1: Math.round(input.y1), x2: Math.round(input.x2), y2: Math.round(input.y2),
      text: "", color: "#f0b35a",
    });
  });
  autosave.markDirty();
  toast(`${input.type === "arrow" ? "Arrow" : "Rectangle"} annotation added`);
}

function deleteAnnotation(annotation) {
  if (!requireEdit("all")) return;
  if (!annotation) return;
  const warning = deletedAttachmentsWarning(state.topology, "annotation", annotation.id);
  if (warning && !window.confirm(`Delete this annotation?${warning}`)) return;
  state.commit((topology) => {
    topology.annotations = (topology.annotations || []).filter((item) => item.id !== annotation.id);
  });
  state.select(null, null);
  autosave.markDirty();
  toast("Annotation deleted · Undo is available");
}

function openTextAnnotationDialog(point) {
  pendingAnnotationPoint = { x: Math.round(point.x), y: Math.round(point.y) };
  elements["annotation-form"].reset();
  elements["annotation-form"].elements.color.value = "#f0b35a";
  elements["annotation-dialog"].showModal();
  requestAnimationFrame(() => elements["annotation-form"].elements.text.focus());
}

function saveTextAnnotation(event) {
  event.preventDefault();
  if (!requireEdit("all")) return;
  if (!pendingAnnotationPoint) return;
  const form = new FormData(event.currentTarget);
  state.commit((topology) => {
    topology.annotations ||= [];
    topology.annotations.push({
      id: crypto.randomUUID(), type: "text",
      x1: pendingAnnotationPoint.x, y1: pendingAnnotationPoint.y,
      x2: pendingAnnotationPoint.x, y2: pendingAnnotationPoint.y,
      text: String(form.get("text")).trim(), color: String(form.get("color")),
    });
  });
  pendingAnnotationPoint = null;
  autosave.markDirty();
  elements["annotation-dialog"].close();
  toast("Text annotation added");
  selectCanvasTool("select");
}

async function openResources() {
  shareEntries = await api.listShares(state.topology.id);
  createdShareURL = "";
  renderResources();
  elements["resources-dialog"].showModal();
}

function resourceTarget() {
  const selection = state.selection;
  if (!selection || !["rack", "device", "port", "link"].includes(selection.type)) return { targetKind: "topology", targetId: state.topology.id, label: state.topology.name };
  return { targetKind: selection.type, targetId: selection.id, label: resourceTargetLabel(selection) };
}

function resourceTargetLabel(selection) {
  if (selection.type === "rack") {
    const rack = (state.topology.racks || []).find((item) => item.id === selection.id);
    return `RACK · ${rack?.name || selection.id.slice(0, 8)}`;
  }
  if (selection.type === "device") {
    const device = (state.topology.devices || []).find((item) => item.id === selection.id);
    return `DEVICE · ${device?.name || selection.id.slice(0, 8)}`;
  }
  if (selection.type === "port") {
    const found = findPort(state.topology, selection.id);
    return `PORT · ${found ? `${found.device.name} / ${found.port.label}` : selection.id.slice(0, 8)}`;
  }
  const link = (state.topology.links || []).find((item) => item.id === selection.id);
  const source = link && findPort(state.topology, link.sourcePortId);
  const target = link && findPort(state.topology, link.targetPortId);
  return `LINK · ${source && target ? `${source.device.name}:${source.port.label} → ${target.device.name}:${target.port.label}` : selection.id.slice(0, 8)}`;
}

function renderResources() {
  if (!state.topology) return;
  const target = resourceTarget();
  elements["resource-target"].textContent = target.label;

  const documents = state.topology.documentationLinks || [];
  elements["documentation-list"].innerHTML = documents.length ? documents.map((item) => `<article class="resource-card">
    <header><span>${escapeHTML(item.targetKind.toUpperCase())}</span><b>${escapeHTML(item.label)}</b></header>
    <p class="document-url">${escapeHTML(item.url)}</p>
    <footer>${embeddableDocumentationURL(item.url) ? `<button type="button" data-document-embed="${escapeHTML(item.id)}">EMBED</button>` : ""}<a href="${escapeHTML(item.url)}" target="_blank" rel="noopener noreferrer">OPEN ↗</a><button type="button" class="danger" data-document-delete="${escapeHTML(item.id)}">DELETE</button></footer>
  </article>`).join("") : `<p class="resources-empty">No documentation attached.</p>`;

  const created = createdShareURL ? `<article class="resource-card share-created"><header><span>NEW LINK · COPY NOW</span><b>SECRET SHOWN ONCE</b></header><input readonly value="${escapeHTML(createdShareURL)}"><footer><button type="button" data-share-copy="${escapeHTML(createdShareURL)}">COPY LINK</button></footer></article>` : "";
  elements["share-list"].innerHTML = created + (shareEntries.length ? shareEntries.map((share) => `<article class="resource-card"><header><span>${escapeHTML(share.name)}</span><b>${share.expiresAt ? `EXPIRES ${escapeHTML(new Date(share.expiresAt).toLocaleString())}` : "NO EXPIRY"}</b></header><footer><button type="button" class="danger" data-share-delete="${escapeHTML(share.id)}">REVOKE</button></footer></article>`).join("") : `<p class="resources-empty">No active read-only shares.</p>`);
}

// Only HTTPS documentation is framed (the CSP allows frame-src https: only);
// plain-HTTP links remain available through OPEN.
function embeddableDocumentationURL(value) {
  try {
    return new URL(String(value)).protocol === "https:";
  } catch {
    return false;
  }
}

async function saveDocumentationLink(event) {
  event.preventDefault();
  const documentationForm = event.currentTarget; // null once the handler has awaited
  const form = new FormData(documentationForm);
  const url = String(form.get("url")).trim();
  if (!validateDocumentationURL(url)) throw new Error("Documentation URL must be credential-free HTTP(S)");
  const target = resourceTarget();
  await ownWrite(() => api.createDocumentationLink(state.topology.id, {
    targetKind: target.targetKind, targetId: target.targetId, label: String(form.get("label")).trim(), url,
  }), { remember: true });
  documentationForm.reset();
  renderResources();
  toast("Documentation link attached");
}

async function handleDocumentationAction(event) {
  const embedID = event.target.closest("[data-document-embed]")?.dataset.documentEmbed;
  const deleteID = event.target.closest("[data-document-delete]")?.dataset.documentDelete;
  if (embedID) {
    const item = (state.topology.documentationLinks || []).find((candidate) => candidate.id === embedID);
    const embeddable = embeddableDocumentationURL(item?.url);
    elements["documentation-preview"].src = embeddable ? item.url : "about:blank";
    elements["documentation-preview"].hidden = !embeddable;
  }
  if (deleteID) {
    await ownWrite(() => api.deleteDocumentationLink(state.topology.id, deleteID), { remember: true });
    elements["documentation-preview"].hidden = true;
    renderResources();
  }
}

/** Queue an own share write, then reload the map; a revision past that one write holds someone else's edits. */
function shareWrite(write) {
  return topologyWrites.run(async () => {
    const { id, revision } = state.topology;
    const result = await write(id);
    const topology = await api.getTopology(id);
    receiveTopology(topology, { own: topology.revision === revision + 1 });
    return result;
  });
}

async function saveShare(event) {
  event.preventDefault();
  const shareForm = event.currentTarget; // null once the handler has awaited
  const form = new FormData(shareForm);
  const expiresValue = String(form.get("expiresAt") || "");
  const created = await shareWrite((id) => api.createShare(id, {
    name: String(form.get("name") || "").trim(),
    ...(expiresValue ? { expiresAt: new Date(expiresValue).toISOString() } : {}),
  }));
  createdShareURL = absoluteShareURL(created.path);
  shareEntries = await api.listShares(state.topology.id);
  shareForm.reset();
  renderResources();
  toast("Read-only share created");
}

async function handleShareAction(event) {
  const copyURL = event.target.closest("[data-share-copy]")?.dataset.shareCopy;
  const deleteID = event.target.closest("[data-share-delete]")?.dataset.shareDelete;
  if (copyURL) {
    await navigator.clipboard.writeText(copyURL);
    toast("Share link copied");
  }
  if (deleteID) {
    await shareWrite((id) => api.deleteShare(id, deleteID));
    shareEntries = await api.listShares(state.topology.id);
    renderResources();
    toast("Read-only share revoked");
  }
}

async function runExportAction(action) {
  await action();
  closeExportMenu();
}

async function runLazyExport(name, ...arguments_) {
  exportModulePromise ||= import("./export.js");
  const module = await exportModulePromise;
  const operation = module[name];
  if (typeof operation !== "function") throw new Error(`Export format ${name} is unavailable`);
  await runExportAction(() => operation(...arguments_));
}

function closeExportMenu() {
  elements["export-menu"].open = false;
  elements["export-menu"].querySelector("summary")?.focus();
}

/** Open rack creation at the chosen canvas point or at the usual toolbar position. */
function openRackDialog(target = null) {
  if (!requireEdit("all") || (target && target.topologyID !== state.topology.id)) return;
  pendingRackTarget = target;
  const racks = state.topology?.racks || [];
  const source = document.getElementById("rack-color-source");
  source.replaceChildren(new Option("Choose a rack…", ""), ...racks.map((rack) =>
    new Option(`${rack.name} · ${rack.color}`, rack.color)));
  document.getElementById("rack-color-source-field").hidden = racks.length === 0;
  elements["rack-dialog"].showModal();
}

/** Create a rack at the requested point, arranging new room members once. */
async function installRack(event) {
  event.preventDefault();
  if (!requireEdit("all")) return;
  const target = pendingRackTarget, topologyID = state.topology.id;
  const form = new FormData(event.currentTarget);
  const index = (state.topology.racks || []).length;
  const rack = {
    id: crypto.randomUUID(), name: String(form.get("name")), heightU: Number(form.get("heightU")),
    color: String(form.get("color")), positionX: Math.round(target?.x ?? 80 + index * 900),
    positionY: Math.round(target?.y ?? 80),
  };
  const button = event.currentTarget.querySelector("button.primary");
  if (button.disabled) return;
  button.disabled = true;
  try {
    const topology = await updateFrom(() => {
      if (state.topology.id !== topologyID || (target && target.topologyID !== topologyID)) throw new Error("The map changed. Choose the rack position again.");
      if (target?.roomId) {
        const placement = structuredClone(state.topology);
        placement.racks ||= []; placement.racks.push(rack);
        assignRoom(placement, "racks", rack.id, target.roomId);
      }
      return api.createRack(topologyID, rack);
    }, true, "Rack placed");
    if (topology) {
      elements["rack-dialog"].close();
      state.select("rack", rack.id);
      requestAnimationFrame(() => canvas.fit());
    }
  } finally { button.disabled = false; }
}

function deviceTargetLabel(target) {
  const rack = state.topology?.racks?.find((item) => item.id === target.rackId);
  return target.rackId ? `${rack?.name || "Rack"} · ${normalizeRackFace(target.rackFace).toUpperCase()} · U${target.rackUnit}`
    : `CANVAS · X ${Math.round(target.x)} · Y ${Math.round(target.y)}`;
}

/** Open the creation menu at the requested location, limiting rack slots to devices. */
function openDeviceContextMenu(target, screen) {
  const menu = document.getElementById("device-context-menu");
  deviceContextTarget = { ...target, topologyID: state.topology.id };
  document.getElementById("add-room-here-button").hidden = Boolean(target.rackId);
  document.getElementById("add-rack-here-button").hidden = Boolean(target.rackId);
  document.getElementById("device-context-location").textContent = deviceTargetLabel(target);
  menu.showPopover();
  menu.style.left = `${Math.max(8, Math.min(screen.x, window.innerWidth - menu.offsetWidth - 8))}px`;
  menu.style.top = `${Math.max(8, Math.min(screen.y, window.innerHeight - menu.offsetHeight - 8))}px`;
  document.getElementById("add-device-here-button").focus();
}

/** Install catalog hardware at the requested location, or below existing free devices. */
async function installDevice(event) {
  event.preventDefault();
  const target = pendingDeviceTarget;
  const topologyID = state.topology.id;
  const form = new FormData(event.currentTarget);
	const catalog = await loadCatalogModule();
	const profile = catalog.hardwareCatalog.find((candidate) => candidate.vendor === form.get("vendor") && candidate.model === form.get("model"));
	if (!profile) throw new Error("Select a hardware catalog profile");
	const device = catalog.instantiateProfile(profile, String(form.get("name")), { x: 0, y: 0 });
  const position = canvas.nextDevicePosition(device);
  device.positionX = position.x;
  device.positionY = position.y;
	device.faceplate.vendorColor = String(form.get("color"));
  const button = elements["device-form"].querySelector('button[value="install"]');
  if (button.disabled) return;
  button.disabled = true;
  try {
    const previousIDs = new Set(state.topology.devices.map((item) => item.id));
    const topology = await updateFrom(() => {
      if (state.topology.id !== topologyID || (target && target.topologyID !== topologyID)) throw new Error("The map changed. Choose the device position again.");
      if (target) Object.assign(device, newDevicePlacement(state.topology, device, target));
      return api.createDevice(topologyID, device);
    }, true, "Device installed");
    if (topology) {
      elements["device-dialog"].close();
      const created = topology.devices.find((item) => !previousIDs.has(item.id));
      if (created) state.select("device", created.id);
    }
  } finally { button.disabled = false; }
}

async function openDeviceDialog(target = null) {
  if (!requireEdit("all")) return;
  const topologyID = state.topology.id;
  const catalog = await loadCatalogModule();
  await topologyWrites.tail; // an earlier write's response would replace the upgraded ports
  if (state.topology?.id !== topologyID || (target && target.topologyID !== topologyID)) return;
  // A drag keeps its preview in state.topology; never save that. The upgrade runs on the next open.
  const dragging = canvas.drag || canvas.rackDrag || canvas.roomDrag;
  if (!dragging && catalog.upgradeInstalledPhysicalPorts(state.topology)) {
    await ownWrite(() => api.replaceTopology(state.topology));
  }
  setupHardwareCatalog();
  pendingDeviceTarget = target;
  const note = document.getElementById("device-placement-note");
  note.hidden = !target;
  note.textContent = target ? `PLACE AT ${deviceTargetLabel(target)}${target.rackId ? " · Multi-unit devices extend upward from this unit." : ""}` : "";
  elements["device-dialog"].showModal();
}

async function loadCatalogModule() {
  catalogModulePromise ||= import("./catalog.js");
  catalogModule ||= await catalogModulePromise;
  return catalogModule;
}

/** Place a configured server below existing free hardware, including taller access points. */
async function installStaticServer(event) {
  event.preventDefault();
  const form = new FormData(event.currentTarget);
  const units = Number(form.get("units"));
  const server = instantiateGenericServerBack({
    name: form.get("name"), model: form.get("model"), units, color: form.get("color"),
    cards: pendingServerCards.map(({ typeKey, label, portCount }) => ({ typeKey, label, portCount })),
  }, { x: 0, y: 0 });
  const position = canvas.nextDevicePosition(server);
  server.positionX = position.x;
  server.positionY = position.y;
  await updateFrom(() => api.createDevice(state.topology.id, server), true, "Generic server back installed");
  elements["static-server-dialog"].close();
}

async function openPatchPanelDialog() {
  await loadCatalogModule();
  elements["patch-panel-form"].reset();
  setupPatchPanelCatalog();
  elements["patch-panel-dialog"].showModal();
}

function setupPatchPanelCatalog(preferredModel = "Cat6a copper panel 24") {
  const form = elements["patch-panel-form"];
  const profiles = catalogModule.patchPanelProfiles();
  form.elements.model.replaceChildren(...profiles.map((profile) => new Option(
    `${profile.model} · ${profile.units}U`,
    profile.model,
  )));
  if (profiles.some((profile) => profile.model === preferredModel)) form.elements.model.value = preferredModel;
  updatePatchPanelProfile();
}

function selectedPatchPanelProfile() {
  const model = elements["patch-panel-form"].elements.model.value;
  return catalogModule?.patchPanelProfiles().find((profile) => profile.model === model);
}

function updatePatchPanelProfile() {
  const profile = selectedPatchPanelProfile();
  if (!profile) return;
  const form = elements["patch-panel-form"];
  form.elements.color.value = profile.color;
  const count = profile.groups.reduce((total, group) => total + group.count, 0);
  const media = profile.groups.map((group) => group.type.replaceAll("_", " ")).join(" · ");
  elements["patch-panel-profile-summary"].textContent = `${profile.units}U · ${count} FRONT JACKS + ${count} REAR TERMINATIONS · ${media} — Front and rear occupancy are tracked independently.`;
  renderPatchPanelMiniature();
}

function renderPatchPanelMiniature() {
  const profile = selectedPatchPanelProfile();
  if (!profile) return;
  const count = profile.groups.reduce((total, group) => total + group.count, 0);
  const preview = document.getElementById("patch-panel-jack-preview");
  document.getElementById("patch-panel-preview-label").textContent = `${profile.model.toUpperCase()} · FRONT / REAR READY`;
  preview.closest(".patch-panel-miniature").style.setProperty("--panel-preview-color", elements["patch-panel-form"].elements.color.value);
  document.getElementById("patch-panel-jack-preview").innerHTML = Array.from(
    { length: Math.min(count, 48) },
    (_, index) => `<i>${index + 1}</i>`,
  ).join("");
}

/** Place a new patch panel after existing free hardware without overlapping larger panels. */
async function installPatchPanel(event) {
  event.preventDefault();
  const form = new FormData(event.currentTarget);
  const catalog = await loadCatalogModule();
  const profile = catalog.patchPanelProfiles().find((candidate) => candidate.model === form.get("model"));
  if (!profile) throw new Error("Select a patch-panel model");
  const panel = catalog.instantiateProfile(profile, String(form.get("name")), { x: 0, y: 0 });
  const position = canvas.nextDevicePosition(panel);
  panel.positionX = position.x;
  panel.positionY = position.y;
  panel.faceplate.vendorColor = String(form.get("color"));
  const topology = await updateFrom(() => api.createDevice(state.topology.id, panel), true, "Patch panel installed");
  if (topology) elements["patch-panel-dialog"].close();
}

function refreshPatchPanelControls() {
  const availability = panelMapAvailability(state.topology);
  const button = document.getElementById("patch-panel-map-button");
  button.dataset.ready = String(availability.ready);
  button.title = availability.message;
  button.setAttribute("aria-label", availability.ready ? "Open Panel Map" : `Panel Map unavailable. ${availability.message}`);
  if (!elements["patch-panel-map-dialog"].open) return;
  fillPatchPanelSelects();
  renderPatchPanelMappingPreview();
}

function openPatchPanelMapDialog() {
  const availability = panelMapAvailability(state.topology);
  if (!availability.ready) {
    notifications.push(`PANEL MAP UNAVAILABLE · ${availability.message}`, "error");
    return;
  }
  elements["patch-panel-map-form"].reset();
  elements["patch-panel-map-form"].elements.rearChannelId.value = crypto.randomUUID();
  const rearChannelIDs = new Set((state.topology.links || []).map((link) => link.rearChannelId).filter(Boolean));
  elements["patch-panel-map-form"].elements.rearChannelName.value = `CHANNEL ${String(rearChannelIDs.size + 1).padStart(2, "0")}`;
  fillPatchPanelSelects(true);
  renderPatchPanelMappingPreview();
  elements["patch-panel-map-dialog"].showModal();
}

function fillPatchPanelSelects(selectDefaults = false) {
  const panels = patchPanelDevices(state.topology);
  const form = elements["patch-panel-map-form"];
  const sourceValue = selectDefaults ? panels[0]?.id : form.elements.sourceDeviceId.value;
  const targetValue = selectDefaults ? panels[1]?.id : form.elements.targetDeviceId.value;
  for (const [name, value] of [["sourceDeviceId", sourceValue], ["targetDeviceId", targetValue]]) {
    const select = form.elements[name];
    select.replaceChildren(...panels.map((panel) => new Option(`${panel.name} · ${panel.ports.length} PORTS`, panel.id)));
    if (panels.some((panel) => panel.id === value)) select.value = value;
  }
}

function renderPatchPanelMappingPreview() {
  const form = elements["patch-panel-map-form"];
  const sourceStart = Number(form.elements.sourceStart.value);
  const sourceEnd = Number(form.elements.sourceEnd.value);
  const targetStart = Number(form.elements.targetStart.value);
  const calculatedEnd = targetStart + Math.max(0, sourceEnd - sourceStart);
  elements["patch-map-target-end"].textContent = Number.isFinite(calculatedEnd) ? String(calculatedEnd) : "—";
  try {
    const plan = planPatchPanelMapping(state.topology, Object.fromEntries(new FormData(form)));
    const channelType = plan.links[0]?.rearChannelType === "tube" ? "TUBE / BÜNDELADER" : "DISCRETE BUNDLE";
    const channelLabel = `${plan.channels.length} ${plan.channels.length === 1 ? channelType : channelType === "TUBE / BÜNDELADER" ? "TUBES / BÜNDELADER" : "DISCRETE BUNDLES"}`;
    elements["patch-map-count"].textContent = `${plan.links.length} REAR RUN${plan.links.length === 1 ? "" : "S"} · ${channelLabel}`;
    elements["patch-map-pairs"].innerHTML = plan.sourcePorts.map((port, index) => {
      const channel = plan.channels.find((candidate) => index >= candidate.memberStartIndex && index <= candidate.memberEndIndex);
      return `<span><b>${escapeHTML(plan.source.name)}</b><em><small>REAR</small>${escapeHTML(port.label)}</em><i>↔</i><em><small>REAR</small>${escapeHTML(plan.targetPorts[index].label)}</em><b>${escapeHTML(plan.target.name)}</b><u>${escapeHTML(channel?.rearChannelName || "LEGACY CHANNEL")}</u></span>`;
    }).join("");
    elements["patch-map-error"].textContent = "";
    elements["create-patch-map-button"].disabled = false;
    return plan;
  } catch (error) {
    elements["patch-map-count"].textContent = "NOT READY";
    elements["patch-map-pairs"].replaceChildren();
    elements["patch-map-error"].textContent = error.message;
    elements["create-patch-map-button"].disabled = true;
    return null;
  }
}

async function createPatchPanelMapping(event) {
  event.preventDefault();
  const plan = renderPatchPanelMappingPreview();
  if (!plan) return;
  const topology = await updateFrom(
    () => api.createLinks(state.topology.id, plan.links),
    true,
    `${plan.links.length} panel backports mapped`,
  );
  if (topology) elements["patch-panel-map-dialog"].close();
}

function openStaticServerDialog() {
  elements["static-server-form"].reset();
  pendingServerCards = defaultServerCards().map(newServerCardDraft);
  renderServerCardBuilder();
  elements["static-server-dialog"].showModal();
}

function addServerCard() {
  const units = Number(elements["static-server-form"].elements.units.value);
  if (pendingServerCards.length >= serverSlotCapacity(units)) {
    showError(new Error(`${units}U rear chassis has no free card slots`));
    return;
  }
  pendingServerCards.push(newServerCardDraft({ typeKey: "sfp28", label: "DATA", portCount: 2 }));
  renderServerCardBuilder();
  elements["server-card-list"].lastElementChild?.scrollIntoView({ block: "nearest", behavior: "smooth" });
}

function newServerCardDraft(card) {
  serverCardSequence += 1;
  return { id: `server-card-${serverCardSequence}`, ...card };
}

function handleServerCardClick(event) {
  const button = event.target.closest("[data-remove-server-card]");
  if (!button) return;
  pendingServerCards = pendingServerCards.filter((card) => card.id !== button.dataset.removeServerCard);
  renderServerCardBuilder();
}

function handleServerCardChange(event) {
  const row = event.target.closest("[data-server-card-id]");
  const draft = pendingServerCards.find((card) => card.id === row?.dataset.serverCardId);
  if (!draft) return;
  if (event.target.matches("[data-server-card-type]")) {
    const previousType = serverCardType(draft.typeKey);
    const nextType = serverCardType(event.target.value);
    draft.typeKey = nextType.key;
    if (!nextType.portCounts.includes(Number(draft.portCount))) draft.portCount = nextType.portCounts[0];
    if (!draft.label || draft.label === previousType?.defaultLabel) draft.label = nextType.defaultLabel;
    renderServerCardBuilder();
    return;
  }
  if (event.target.matches("[data-server-card-count]")) draft.portCount = Number(event.target.value);
  renderServerBackPreview();
}

function handleServerCardInput(event) {
  if (!event.target.matches("[data-server-card-label]")) return;
  const row = event.target.closest("[data-server-card-id]");
  const draft = pendingServerCards.find((card) => card.id === row?.dataset.serverCardId);
  if (!draft) return;
  draft.label = event.target.value;
  renderServerBackPreview();
}

function renderServerCardBuilder() {
  const units = Number(elements["static-server-form"].elements.units.value);
  const capacity = serverSlotCapacity(units);
  elements["server-card-count"].textContent = `${pendingServerCards.length} / ${capacity} SLOTS`;
  elements["server-card-count"].classList.toggle("is-over", pendingServerCards.length > capacity);
  elements["install-server-button"].disabled = !pendingServerCards.length || pendingServerCards.length > capacity;
  document.getElementById("add-server-card").disabled = pendingServerCards.length >= capacity;
  const typeOptions = (selected) => ServerCardTypes.map((type) =>
    `<option value="${type.key}" ${type.key === selected ? "selected" : ""}>${escapeHTML(type.label)}</option>`).join("");
  elements["server-card-list"].innerHTML = pendingServerCards.length ? pendingServerCards.map((draft, index) => {
    const type = serverCardType(draft.typeKey);
    const counts = type.portCounts.map((count) => `<option value="${count}" ${count === Number(draft.portCount) ? "selected" : ""}>${count} PORT${count === 1 ? "" : "S"}</option>`).join("");
    return `<div class="server-card-row" data-server-card-id="${draft.id}">
      <b class="server-slot-number">S${index + 1}</b>
      <label><span>CARD FAMILY</span><select data-server-card-type>${typeOptions(type.key)}</select></label>
      <label><span>CARD LABEL</span><input data-server-card-label maxlength="30" value="${escapeHTML(draft.label)}" required></label>
      <label><span>PORTS</span><select data-server-card-count>${counts}</select></label>
      <button type="button" class="danger server-remove-card" data-remove-server-card="${draft.id}" aria-label="Remove slot ${index + 1}">×</button>
    </div>`;
  }).join("") : `<p class="server-card-empty">NO REAR CARDS INSTALLED<br><span>Add a card to create physical cable endpoints.</span></p>`;
  renderServerBackPreview();
}

function renderServerBackPreview() {
  const form = elements["static-server-form"];
  const units = Number(form.elements.units.value);
  const capacity = serverSlotCapacity(units);
  const color = form.elements.color.value;
  const slots = Array.from({ length: capacity }, (_, index) => {
    const draft = pendingServerCards[index];
    if (!draft) return `<div class="server-preview-slot is-empty"><b>S${index + 1}</b><span>EMPTY BAY</span></div>`;
    const type = serverCardType(draft.typeKey);
    const kind = type.portType.startsWith("QSFP") ? "qsfp" : type.portType.startsWith("SFP") ? "sfp" :
      type.portType === "Console" ? "console" : type.portType === "Power" ? "power" : type.portType === "DSL_RJ11" ? "dsl" : type.portType === "COAX_F" ? "coax" : "rj45";
    const connectors = Array.from({ length: Number(draft.portCount) }, () => `<i class="is-${kind}"></i>`).join("");
    return `<div class="server-preview-slot" data-zone="${type.zone}"><b>S${index + 1} · ${escapeHTML(draft.label || type.defaultLabel)}</b><span>${connectors}</span><em>${escapeHTML(type.label)}</em></div>`;
  }).join("");
  elements["server-back-preview"].style.setProperty("--server-units", units);
  elements["server-back-preview"].style.setProperty("--server-preview-height", `${96 + units * 58}px`);
  elements["server-back-preview"].style.setProperty("--server-color", color);
  elements["server-back-preview"].innerHTML = `<div class="server-preview-service"><i></i><i></i><b>FANS / PSU BUS</b></div><div class="server-preview-slots">${slots}</div>`;
}

function setupHardwareCatalog(preferredVendor = "Cisco", preferredFamily = "all") {
	if (!catalogModule) return;
	const form = elements["device-form"];
	form.elements.filter.value = "";
	updateHardwareSearch();
	const familySelect = form.elements.family;
	const vendorSelect = form.elements.vendor;
	const families = catalogModule.catalogFamilies();
	const selectedFamily = families.some((family) => family.id === preferredFamily) ? preferredFamily : "all";
	familySelect.replaceChildren(...families.map((family) => new Option(`${family.label} · ${family.count}`, family.id)));
	familySelect.value = selectedFamily;
	const fillVendors = (preferred = "") => {
		const vendors = catalogModule.catalogVendors(familySelect.value);
		const selectedVendor = vendors.includes(preferred) ? preferred : vendors[0] || "";
		vendorSelect.replaceChildren(...vendors.map((vendor) => new Option(vendor, vendor)));
		vendorSelect.value = selectedVendor;
		vendorSelect.disabled = vendors.length === 0;
		fillHardwareModels(selectedVendor);
	};
	familySelect.onchange = () => {
		form.elements.filter.value = "";
		updateHardwareSearch();
		fillVendors();
	};
	vendorSelect.onchange = () => {
		form.elements.filter.value = "";
		updateHardwareSearch();
		fillHardwareModels(vendorSelect.value);
	};
	form.elements.filter.oninput = updateHardwareSearch;
	form.elements.filter.onkeydown = (event) => {
		if (event.key !== "Enter") return;
		event.preventDefault();
		document.querySelector("#device-search-results button")?.focus();
	};
	form.elements.model.onchange = updateHardwareSummary;
	fillVendors(preferredVendor);
}

function updateHardwareSearch() {
	const form = elements["device-form"];
	const query = form.elements.filter.value.trim();
	const panel = document.getElementById("device-search-panel");
	const results = document.getElementById("device-search-results");
	const status = document.getElementById("device-search-status");
	panel.hidden = !query;
	const profiles = query ? catalogModule.searchHardwareProfiles(query) : [];
	status.textContent = !query ? "" : profiles.length
		? `${profiles.length} device${profiles.length === 1 ? "" : "s"} found across all providers. Select a device below.`
		: "No devices found. Try another model, SKU, or provider.";
	results.replaceChildren(...profiles.map((profile) => {
		const item = document.createElement("li");
		const button = document.createElement("button");
		button.type = "button";
		const title = document.createElement("strong");
		title.textContent = profile.model;
		const details = document.createElement("span");
		details.textContent = [profile.vendor, profile.family || profile.category, profile.sku].filter(Boolean).join(" · ");
		button.append(title, details);
		button.addEventListener("click", () => {
			setupHardwareCatalog(profile.vendor, profile.family || "all");
			form.elements.model.value = profile.model;
			updateHardwareSummary();
			form.elements.model.focus();
		});
		item.append(button);
		return item;
	}));
}

function fillHardwareModels(vendor) {
	const form = elements["device-form"];
	const select = form.elements.model;
	const previous = select.value;
	const profiles = catalogModule.modelsForVendor(vendor, form.elements.family.value);
	select.replaceChildren(...profiles.map((profile) => new Option(
		`${profile.model}${profile.sku ? ` · ${profile.sku}` : ""}`,
		profile.model,
	)));
	if (profiles.some((profile) => profile.model === previous)) select.value = previous;
	select.disabled = profiles.length === 0;
	updateHardwareSummary();
}

function updateHardwareSummary() {
	const form = elements["device-form"];
	const profile = catalogModule.hardwareCatalog.find((candidate) => candidate.vendor === form.elements.vendor.value && candidate.model === form.elements.model.value);
	if (!profile) {
		document.getElementById("catalog-profile-summary").textContent = "NO HARDWARE PROFILES MATCH THIS FILTER";
		return;
	}
	const ports = profile.groups.reduce((sum, group) => sum + group.count, 0);
	const media = profile.groups.map((group) => `${group.count}× ${group.type.replaceAll("_", " ")}`).join(" · ");
	const lifecycle = profile.lifecycle ? ` · ${profile.lifecycle.toUpperCase()}` : "";
	const fidelity = profile.fidelity === "family" ? " · FAMILY-EQUIVALENT PANEL" :
		profile.fidelity === "modular" ? " · MODULAR CHASSIS" : profile.fidelity ? " · VERIFIED PANEL" : "";
	const labelFidelity = profile.portLayout?.labelFidelity === "exact" ? " · SOURCE-VERIFIED PORT LEGENDS" :
		profile.portLayout?.labelFidelity === "generic" ? " · GENERIC PORT LEGENDS" :
		profile.portLayout?.labelFidelity === "modular" ? " · MODULE-DEPENDENT PORT LEGENDS" : " · FAMILY PORT LEGENDS";
	const positionFidelity = profile.portLayout?.positionFidelity === "exact" ? " · SOURCE-VERIFIED FACEPLATE" :
		profile.portLayout?.positionFidelity === "generic" ? " · GENERIC FACEPLATE" :
		profile.portLayout?.positionFidelity === "modular" ? " · MODULE-DEPENDENT FACEPLATE" : " · SCHEMATIC FACEPLATE";
	const family = profile.family ? `${profile.family.toUpperCase()} · ` : "";
	const placement = profile.placement ? ` · ${profile.placement.toUpperCase()}` : "";
	const note = profile.note ? ` — ${profile.note}` : "";
	document.getElementById("catalog-profile-summary").textContent = `${family}${profile.category.toUpperCase()} · ${profile.units}U · ${ports} INTERFACES${placement}${lifecycle}${fidelity}${labelFidelity}${positionFidelity} — ${media}${note}`;
	form.elements.color.value = profile.color;
	form.elements.name.value = profile.model;
}

async function importCatalog(event) {
	const file = event.target.files?.[0];
	event.target.value = "";
	if (!file) return;
	try {
		const profiles = JSON.parse(await file.text());
		const catalog = await loadCatalogModule();
		const count = catalog.registerProfiles(profiles);
		setupHardwareCatalog(profiles[0]?.vendor, profiles[0]?.family || "all");
		toast(`${count} hardware profile${count === 1 ? "" : "s"} imported`);
	} catch (error) { showError(error); }
}

/** Persist a cable with endpoint-appropriate media and VLAN defaults. */
async function createLink(sourceBox, targetBox) {
  const link = {
    id: "", sourceDeviceId: sourceBox.device.id, sourcePortId: sourceBox.port.id,
    targetDeviceId: targetBox.device.id, targetPortId: targetBox.port.id,
    ...defaultCableProperties(sourceBox.port, targetBox.port), notes: "",
  };
  await updateFrom(() => api.createLink(state.topology.id, link), true, "Cable patched");
}

async function deleteLink(link) {
  if (!requireEdit("cabling")) return;
  if (!window.confirm(`Disconnect this cable?${deletedAttachmentsWarning(state.topology, "link", link.id)}`)) return;
  await updateFrom(() => api.deleteLink(state.topology.id, link.id), true, "Cable disconnected");
  state.select(null, null);
}

function openLinkGroupDialog(sourceLink, targetLink) {
  if (!sourceLink || !targetLink) return;
  const defaults = defaultGroupInput(state.topology, sourceLink.id, targetLink.id);
  const form = elements["link-group-form"];
  form.dataset.sourceLinkId = sourceLink.id;
  form.dataset.targetLinkId = targetLink.id;
  form.elements.name.value = defaults.name;
  form.elements.notes.value = defaults.notes;
  form.elements.primaryLinkId.replaceChildren(...defaults.memberLinkIds.map((linkID) => {
    const link = state.topology.links.find((candidate) => candidate.id === linkID);
    return new Option(describeLink(link), linkID);
  }));
  form.elements.primaryLinkId.value = defaults.primaryLinkId;
  const mode = form.querySelector(`input[name="mode"][value="${defaults.mode}"]`);
  if (mode) mode.checked = true;
  elements["link-group-summary"].textContent = `${defaults.memberLinkIds.length} physical cables will belong to this persistent group. Drag another cable onto any member to add it later.`;
  toggleFailoverPrimary();
  elements["link-group-dialog"].showModal();
}

function toggleFailoverPrimary() {
  const form = elements["link-group-form"];
  const isFailover = form.elements.mode.value === "Failover";
  document.getElementById("failover-primary-field").hidden = !isFailover;
  form.elements.primaryLinkId.required = isFailover;
}

function describeLink(link) {
  if (!link) return "Unavailable cable";
  const source = findPort(state.topology, link.sourcePortId);
  const target = findPort(state.topology, link.targetPortId);
  return `${source?.device.name || "Unknown"} / ${source?.port.label || "?"} → ${target?.device.name || "Unknown"} / ${target?.port.label || "?"}`;
}

async function saveLinkGroup(event) {
  event.preventDefault();
  const form = event.currentTarget;
  const data = new FormData(form);
  const { sourceLinkId, targetLinkId } = form.dataset;
  try {
    let plan;
    await ownWrite(async () => {
      // Plan against the map as it is when this write runs, not when the form was submitted.
      plan = planLinkGroup(state.topology, sourceLinkId, targetLinkId, {
        mode: String(data.get("mode")),
        name: String(data.get("name")),
        primaryLinkId: String(data.get("primaryLinkId") || ""),
        notes: String(data.get("notes")),
      });
      let topology = state.topology;
      for (const groupID of plan.deleteGroupIDs) {
        topology = await api.deleteLinkGroup(topology.id, groupID, topology.revision);
      }
      return plan.action === "create" ?
        api.createLinkGroup(topology.id, plan.group, topology.revision) :
        api.updateLinkGroup(topology.id, plan.group, topology.revision);
    }, { remember: true });
    queueAnalysis();
    elements["link-group-dialog"].close();
    toast(`${plan.group.mode === "MCLAG" ? "MC-LAG" : plan.group.mode} group saved`);
  } catch (error) {
    showError(error);
    if (state.topology) receiveTopology(await api.getTopology(state.topology.id));
  }
}

/** One selectable member row for the switch system and firewall cluster dialogs. */
function memberOptionLabel(candidate, membership, available, selected, ownID) {
  const label = document.createElement("label");
  label.className = `switch-member-option${available ? "" : " is-unavailable"}`;
  const membershipLabel = membership && membership.id !== ownID ? ` · IN ${membership.name}` : "";
  label.innerHTML = `<input type="checkbox" name="deviceId" value="${escapeHTML(candidate.id)}" ${selected.has(candidate.id) ? "checked" : ""} ${available ? "" : "disabled"}><span><b>${escapeHTML(candidate.name)}</b><small>${escapeHTML(candidate.faceplate?.vendor || "GENERIC")} · ${escapeHTML(candidate.model)}${escapeHTML(membershipLabel)}</small></span>`;
  return label;
}

async function removeLinkFromGroup(link, group) {
  if (!window.confirm(`Remove this cable from ${group.name}?`)) return;
  if (group.linkIds.length <= 2) {
    await updateFrom(() => api.deleteLinkGroup(state.topology.id, group.id), true, "Link group removed");
  } else {
    const next = structuredClone(group);
    next.linkIds = next.linkIds.filter((linkID) => linkID !== link.id);
    if (next.mode === "Failover" && next.primaryLinkId === link.id) next.primaryLinkId = next.linkIds[0];
    await updateFrom(() => api.updateLinkGroup(state.topology.id, next), true, "Cable removed from group");
  }
  renderInspector();
}

function openSwitchSystemDialog(device, system = null) {
  if (!device || device.category !== "Switch") return;
  const form = elements["switch-system-form"];
  form.dataset.systemId = system?.id || "";
  form.elements.name.value = system?.name || `${device.name} SYSTEM`;
  form.elements.notes.value = system?.notes || "";
  form.elements.mode.replaceChildren(...SwitchSystemModes.map((mode) => new Option(mode.label, mode.value)));
  const vendor = String(device.faceplate?.vendor || "").toLowerCase();
  const inferredMode = vendor.includes("aruba") ? "VSF" : vendor.includes("fortinet") ? "MCLAG" : vendor.includes("cisco") ? "StackWise" : "Stack";
  form.elements.mode.value = system?.mode || inferredMode;

  const selected = new Set(system?.deviceIds || [device.id]);
  const candidates = switchSystemCandidates(state.topology, system?.id || "");
  elements["switch-system-members"].replaceChildren(...candidates.map(({ device: candidate, membership, available }) => {
    return memberOptionLabel(candidate, membership, available, selected, system?.id);
  }));
  const updateMemberCount = () => {
    const count = new FormData(form).getAll("deviceId").length;
    elements["switch-system-member-count"].textContent = `${count} SELECTED`;
  };
  elements["switch-system-members"].querySelectorAll('input[name="deviceId"]').forEach((input) => input.addEventListener("change", updateMemberCount));
  updateMemberCount();
  elements["switch-system-dialog"].showModal();
}

async function saveSwitchSystem(event) {
  event.preventDefault();
  const form = event.currentTarget;
  try {
    const data = new FormData(form);
    const existing = (state.topology.switchSystems || []).find((system) => system.id === form.dataset.systemId) || null;
    const system = buildSwitchSystem(existing, {
      name: data.get("name"),
      mode: String(data.get("mode")),
      deviceIds: data.getAll("deviceId").map(String),
      notes: data.get("notes"),
    });
    const topology = await updateFrom(
      () => existing ? api.updateSwitchSystem(state.topology.id, system) : api.createSwitchSystem(state.topology.id, system),
      true,
      `${switchSystemModeLabel(system.mode)} saved as one logical unit`,
    );
    if (topology) elements["switch-system-dialog"].close();
  } catch (error) {
    showError(error);
  }
}

async function removeDeviceFromSwitchSystem(device, system) {
  if (!device || !system || !window.confirm(`Remove ${device.name} from ${system.name}?`)) return;
  if (system.deviceIds.length <= 2) {
    await updateFrom(() => api.deleteSwitchSystem(state.topology.id, system.id), true, "Logical switch system dissolved");
    return;
  }
  const next = structuredClone(system);
  next.deviceIds = next.deviceIds.filter((deviceID) => deviceID !== device.id);
  await updateFrom(() => api.updateSwitchSystem(state.topology.id, next), true, "Physical member removed");
}

async function dissolveSwitchSystem(system) {
  if (!system || !window.confirm(`Dissolve ${system.name}? Physical switches and cables will remain unchanged.`)) return;
  await updateFrom(() => api.deleteSwitchSystem(state.topology.id, system.id), true, "Logical switch system dissolved");
}

function openFirewallClusterDialog(device, cluster = null) {
  if (!device || device.category !== "Firewall") return;
  const form = elements["firewall-cluster-form"];
  form.dataset.clusterId = cluster?.id || "";
  form.dataset.preferredActiveDeviceId = cluster?.activeDeviceId || device.id;
  form.elements.name.value = cluster?.name || `${device.name} HA`;
  form.elements.notes.value = cluster?.notes || "";
  form.elements.mode.replaceChildren(...FirewallClusterModes.map((mode) => new Option(mode.label, mode.value)));
  form.elements.mode.value = cluster?.mode || "ActivePassive";

  const selected = new Set(cluster?.deviceIds || [device.id]);
  const candidates = firewallClusterCandidates(state.topology, cluster?.id || "");
  elements["firewall-cluster-members"].replaceChildren(...candidates.map(({ device: candidate, membership, available }) => {
    return memberOptionLabel(candidate, membership, available, selected, cluster?.id);
  }));
  elements["firewall-cluster-members"].querySelectorAll('input[name="deviceId"]').forEach((input) => input.addEventListener("change", refreshFirewallClusterForm));
  refreshFirewallClusterForm();
  elements["firewall-cluster-dialog"].showModal();
}

function refreshFirewallClusterForm() {
  const form = elements["firewall-cluster-form"];
  const data = new FormData(form);
  const selectedIDs = data.getAll("deviceId").map(String);
  const activeSelect = form.elements.activeDeviceId;
  const previous = activeSelect.value || form.dataset.preferredActiveDeviceId;
  activeSelect.replaceChildren(...selectedIDs.map((deviceID) => {
    const device = state.topology?.devices.find((candidate) => candidate.id === deviceID);
    return new Option(device?.name || "Unknown firewall", deviceID);
  }));
  activeSelect.value = selectedIDs.includes(previous) ? previous : selectedIDs[0] || "";
  form.dataset.preferredActiveDeviceId = activeSelect.value;
  const isActivePassive = form.elements.mode.value === "ActivePassive";
  document.getElementById("firewall-active-device-field").hidden = !isActivePassive;
  activeSelect.required = isActivePassive;
  elements["firewall-cluster-member-count"].textContent = `${selectedIDs.length} SELECTED`;
}

async function saveFirewallCluster(event) {
  event.preventDefault();
  const form = event.currentTarget;
  try {
    const data = new FormData(form);
    const existing = (state.topology.firewallClusters || []).find((cluster) => cluster.id === form.dataset.clusterId) || null;
    const cluster = buildFirewallCluster(existing, {
      name: data.get("name"),
      mode: String(data.get("mode")),
      deviceIds: data.getAll("deviceId").map(String),
      activeDeviceId: data.get("activeDeviceId"),
      notes: data.get("notes"),
    });
    const topology = await updateFrom(
      () => existing ? api.updateFirewallCluster(state.topology.id, cluster) : api.createFirewallCluster(state.topology.id, cluster),
      true,
      `${firewallClusterModeLabel(cluster.mode)} firewall cluster saved`,
    );
    if (topology) elements["firewall-cluster-dialog"].close();
  } catch (error) {
    showError(error);
  }
}

async function removeDeviceFromFirewallCluster(device, cluster) {
  if (!device || !cluster || !window.confirm(`Remove ${device.name} from ${cluster.name}?`)) return;
  if (cluster.deviceIds.length <= 2) {
    await updateFrom(() => api.deleteFirewallCluster(state.topology.id, cluster.id), true, "Firewall cluster dissolved");
    return;
  }
  const next = structuredClone(cluster);
  next.deviceIds = next.deviceIds.filter((deviceID) => deviceID !== device.id);
  if (next.mode === "ActivePassive" && next.activeDeviceId === device.id) next.activeDeviceId = next.deviceIds[0];
  await updateFrom(() => api.updateFirewallCluster(state.topology.id, next), true, "Firewall member removed");
}

async function dissolveFirewallCluster(cluster) {
  if (!cluster || !window.confirm(`Dissolve ${cluster.name}? Physical firewalls and cables will remain unchanged.`)) return;
  await updateFrom(() => api.deleteFirewallCluster(state.topology.id, cluster.id), true, "Firewall cluster dissolved");
}

async function deleteDevice(device) {
  if (!requireEdit("all")) return;
  if (!window.confirm(`Remove ${device.name} and all connected cables?${deletedAttachmentsWarning(state.topology, "device", device.id)}`)) return;
  await updateFrom(() => api.deleteDevice(state.topology.id, device.id), true, "Device removed");
  state.select(null, null);
}

async function deleteRack(rack) {
  if (!requireEdit("all")) return;
  if (!rack || !window.confirm(`Delete ${rack.name}? Mounted devices will be released onto the canvas.${deletedAttachmentsWarning(state.topology, "rack", rack.id)}`)) return;
  await updateFrom(() => api.deleteRack(state.topology.id, rack.id), true, "Rack removed; devices released");
  state.select(null, null);
}

function renderVLANManager() {
  if (!state.topology) return;
  elements["vlan-manager-list"].replaceChildren(...state.topology.vlans.map((vlan) => {
    const row = document.createElement("div");
    row.className = "vlan-manager-row";
    row.style.setProperty("--vlan-color", vlan.colorHex);
    row.innerHTML = `<i></i><b>${vlan.id}</b><span>${escapeHTML(vlan.name)}</span><button type="button" class="${vlan.id === 1 ? "secondary" : "danger"}">${vlan.id === 1 ? "EDIT" : "DELETE"}</button>`;
    row.addEventListener("click", (event) => {
      if (event.target instanceof HTMLButtonElement && vlan.id !== 1) {
        event.stopPropagation();
        if (window.confirm(`Delete VLAN ${vlan.id}? Affected native ports will move to VLAN 1.`)) updateFrom(() => api.deleteVLAN(state.topology.id, vlan.id), true, "VLAN removed");
        return;
      }
      editVLAN(vlan);
    });
    return row;
  }));
}

function editVLAN(vlan) {
  const form = elements["vlan-form"];
  form.dataset.editId = String(vlan.id);
  form.elements.id.value = vlan.id;
  form.elements.id.readOnly = true;
  form.elements.name.value = vlan.name;
  form.elements.colorHex.value = vlan.colorHex;
  form.elements.description.value = vlan.description;
  form.querySelector("button").textContent = "UPDATE NETWORK";
}

async function saveVLAN(event) {
  event.preventDefault();
  const form = event.currentTarget;
  const data = new FormData(form);
  const vlan = { id: Number(data.get("id")), name: String(data.get("name")), colorHex: String(data.get("colorHex")), description: String(data.get("description")) };
  const isEditing = Boolean(form.dataset.editId);
  await updateFrom(() => isEditing ? api.updateVLAN(state.topology.id, vlan) : api.createVLAN(state.topology.id, vlan), true, isEditing ? "VLAN updated" : "VLAN added");
  form.reset(); form.elements.id.readOnly = false; form.elements.colorHex.value = "#42d9c8"; delete form.dataset.editId;
  form.querySelector("button").textContent = "ADD NETWORK";
}

function fillTraceForm() {
  if (!state.topology) return;
  const ports = state.topology.devices.flatMap((device) => device.ports.map((port) => ({ value: port.id, text: `${device.name} / ${port.label}` })));
  for (const name of ["source", "target"]) {
    const select = elements["trace-form"].elements[name];
    const previous = select.value;
    select.replaceChildren(...ports.map((port) => new Option(port.text, port.value)));
    if (ports.some((port) => port.value === previous)) select.value = previous;
  }
  const vlanSelect = elements["trace-form"].elements.vlan;
  vlanSelect.replaceChildren(...state.topology.vlans.map((vlan) => new Option(`${vlan.id} · ${vlan.name}`, vlan.id)));
}

async function tracePath(event) {
  event.preventDefault();
  const form = new FormData(event.currentTarget);
  try {
    const result = await api.trace(state.topology.id, String(form.get("source")), String(form.get("target")), Number(form.get("vlan")));
    state.setTrace(result.linkIds);
    elements["trace-dialog"].close();
    toast(`${result.linkIds.length} cable segment${result.linkIds.length === 1 ? "" : "s"} highlighted`);
  } catch (error) { showError(error); }
}

async function refreshAnalysis() {
  if (!state.topology) return;
  state.setAnalysis(await api.analysis(state.topology.id));
}

function queueAnalysis() {
  clearTimeout(analysisTimer);
  analysisTimer = setTimeout(() => refreshAnalysis().catch(showError), 180);
}

/** Apply server revisions without erasing queued drops or cancelling the current gesture. */
function receiveTopology(topology, { remember = false, submittedVersion, own = false } = {}) {
  if (topology.id !== state.topology?.id || topology.revision < state.topology.revision) return;
  if (submittedVersion !== undefined && submittedVersion !== autosave.version) {
    // The write saved an older local version. Keep newer edits and their dirty
    // state, but advance the revision so their next write uses the server base.
    state.topology.revision = topology.revision;
    state.topology.updatedAt = topology.updatedAt;
    drafts?.capture(state.topology);
    return;
  }
  if (topology.revision === state.topology.revision && drafts?.hasPending(topology.id)) return;
  if (canvas.roomDrag) {
    if (topology.revision === state.topology.revision) return;
    canvas.cancelInteraction();
    toast("Room move cancelled because the shared map changed");
  }
  const gesture = canvas.drag || canvas.rackDrag;
  const preview = gesture?.snapshot?.id === topology.id
    ? [
      ...placementChanges(gesture.snapshot, "devices", state.topology.devices.filter((device) => canvas.drag?.originals.has(device.id) ||
        (canvas.rackDrag && device.rackId === state.selection?.id))),
      ...placementChanges(gesture.snapshot, "racks", (state.topology.racks || []).filter((rack) => canvas.rackDrag && rack.id === state.selection?.id)),
    ] : [];
  let next = topology;
  for (const batch of pendingPlacements) {
    if (batch.topologyID === topology.id) next = applyPlacements(next, batch.changes);
  }
  if (gesture?.snapshot?.id === topology.id) {
    next = applyPlacements(next, preview);
    // Refresh history with remote edits, keeping only this gesture's original placement as its undo baseline.
    gesture.snapshot = applyPlacements(topology, preview.map((change) => ({ ...change, after: change.before })));
  }
  applyTopology(next, { remember, remote: !own });
}

function requestCableRepatch(plan, snapshot) {
  if (!requireEdit("cabling")) return;
  if (!plan.swapLink) {
    saveCableRepatch(plan, snapshot);
    return;
  }
  pendingRepatch = structuredClone({ plan, snapshot });
  const from = repatchEndpointLabel(plan.from, plan.side);
  const to = repatchEndpointLabel(plan.to, plan.side);
  elements["repatch-summary"].replaceChildren(...[
    [plan.link, from, to], [plan.swapLink, to, from],
  ].map(([link, previous, next]) => {
    const row = document.createElement("div");
    const title = document.createElement("strong");
    title.textContent = `${link.cableType} · Cable ${link.id.slice(0, 8)}`;
    const before = document.createElement("p");
    before.textContent = `From: ${previous}`;
    const after = document.createElement("p");
    after.textContent = `To: ${next}`;
    row.append(title, before, after);
    return row;
  }));
  elements["repatch-dialog"].showModal();
}

async function saveCableRepatch(plan, snapshot) {
  if (!requireEdit("cabling")) return;
  await updateFrom(() => {
    // Keep the revision shown during the drag/modal, even when queued behind another write.
    if (state.topology?.id !== snapshot.id || state.topology?.revision !== snapshot.revision) {
      throw new Error("The map changed. Drag the cable end again to review its current connections.");
    }
    return api.repatchLink(snapshot.id, plan.link.id, plan.input, snapshot.revision);
  }, true, plan.swapLink ? "Cable ends swapped" : "Cable repatched");
}

/** Keep an occupied drop out of local state and persistence until explicitly confirmed. */
function requestRackPlacement(devices, snapshot) {
  if (!requireEdit("all")) return;
  try {
    const plan = planRackReplacement(snapshot, devices);
    pendingRackPlacement = { plan, snapshot };
    elements["rack-placement-summary"].replaceChildren(...[
      ...plan.mounted.map((device) => {
        const rack = snapshot.racks.find((item) => item.id === device.rackId);
        const end = device.rackUnit + Math.max(1, Number(device.faceplate?.unitsU) || 1) - 1;
        const range = end === device.rackUnit ? `U${device.rackUnit}` : `U${device.rackUnit}–U${end}`;
        return `Mount ${device.name}: ${rack.name} · ${normalizeRackFace(device.rackFace)} · ${range}`;
      }),
      ...plan.displaced.map((device) => `Move ${device.name} onto the canvas`),
    ].map((label) => {
      const row = document.createElement("p");
      row.textContent = label;
      return row;
    }));
    elements["rack-placement-dialog"].showModal();
  } catch (error) { showError(error); }
}

/** Commit one whole drop, retrying revision races without replaying stale device records. */
async function savePlacements(snapshot, collection, items) {
  const changes = placementChanges(snapshot, collection, items);
  if (collection === "racks") {
    const rackIDs = new Set(items.map(item => item.id));
    changes.push(...placementChanges(snapshot, "devices", state.topology.devices.filter(device => rackIDs.has(device.rackId))));
  }
  if (!changes.length) return;
  const previous = [...pendingPlacements].find((batch) => batch.topologyID === snapshot.id);
  const batch = { topologyID: snapshot.id, changes, keepDirty: previous?.keepDirty ?? autosave.isDirty };
  pendingPlacements.add(batch);
  autosave.markDirty({ capture: false });
  return topologyWrites.run(async () => {
    let latest;
    try {
      if (state.topology?.id !== batch.topologyID) return;
      for (let attempt = 0; attempt < 3; attempt += 1) {
        latest = await api.getTopology(batch.topologyID);
        if (state.topology?.id !== batch.topologyID) return;
        const next = applyPlacements(latest, changes, { checkConflicts: true });
        // Placing onto a newer server revision brings in edits this client did not write.
        const own = latest.revision === state.topology.revision;
        try {
          latest = await api.replaceTopology(next);
          pendingPlacements.delete(batch);
          receiveTopology(latest, { own });
          if (!pendingPlacements.size && !batch.keepDirty && state.topology?.id === batch.topologyID) autosave.markSaved();
          queueAnalysis();
          return latest;
        } catch (error) {
          if (!isRevisionConflict(error) || attempt === 2) throw error;
        }
      }
    } catch (error) {
      pendingPlacements.delete(batch);
      // A lost response can follow a committed write; refresh before rolling the preview back.
      try { latest = await api.getTopology(batch.topologyID); } catch { /* Retain the last known server snapshot. */ }
      if (latest) receiveTopology(latest);
      else if (state.topology?.id === batch.topologyID) autosave.markDirty();
      if (latest && !pendingPlacements.size && !batch.keepDirty && state.topology?.id === batch.topologyID) autosave.markSaved();
      showError(error);
      return null;
    } finally {
      pendingPlacements.delete(batch);
    }
  });
}

async function updateFrom(operation, remember = true, message = "", prepare = () => true) {
  const topologyID = state.topology?.id;
  return topologyWrites.run(async () => {
    if (state.topology?.id !== topologyID) return null;
    // History eligibility and mutation must see all preceding write responses.
    if (!prepare()) return null;
    const wasDirty = autosave.isDirty;
    autosave.markDirty({ capture: false });
    try {
      const topology = await operation();
      receiveTopology(topology, { remember, own: true });
      if (!pendingPlacements.size) autosave.markSaved();
      queueAnalysis();
      if (message) toast(message);
      return topology;
    } catch (error) {
      showError(error);
      if (error.name === "EditorLockedError") {
        if (!wasDirty) autosave.markSaved();
        return null;
      }
      try {
        if (state.topology?.id === topologyID) receiveTopology(await api.getTopology(topologyID));
      } catch {
        // The original error is already visible; a failed recovery must not reject the caller.
      }
      return null;
    }
  });
}

/** Reload the map list after a map's name or organization changed, and follow the map's organization. */
async function refreshMapNavigation(updated) {
  topologySummaries = await api.listTopologies();
  // Another map may have been opened while the list loaded: keep it selected and leave the scope alone.
  if (state.topology?.id !== updated.id) {
    fillTopologySelect(topologySummaries);
    if (state.topology) elements["topology-select"].value = state.topology.id;
    return;
  }
  if (activeOrganizationScope !== ALL_ORGANIZATIONS_SCOPE && activeOrganizationScope !== updated.organizationId) {
    activeOrganizationScope = updated.organizationId;
    rememberOrganizationScope(activeOrganizationScope);
    renderAccountSession();
  }
  fillTopologySelect(topologySummaries);
  elements["topology-select"].value = updated.id;
}

/** Undo and redo can restore an earlier name or organization, which the map list also shows. */
async function historyStep(step, message) {
  const updated = await updateFrom(() => api.replaceTopology(state.topology), false, message, () => {
    if (!step()) return false;
    autosave.markDirty();
    return true;
  });
  const summary = topologySummaries.find((item) => item.id === updated?.id);
  if (summary && ["name", "organizationId", "location"].some((field) => (summary[field] ?? "") !== (updated[field] ?? ""))) {
    await refreshMapNavigation(updated).catch(showError);
  }
}

function undo() { return historyStep(() => state.undo(), "Undo applied"); }
function redo() { return historyStep(() => state.redo(), "Redo applied"); }

async function importBackup(event) {
  const file = event.target.files?.[0];
  event.target.value = "";
  if (!file || !state.topology) return;
  if (!await canLeaveMap()) return;
  // The restore is bound to the map and revision the user saw when starting it.
  const destinationID = state.topology.id, destinationRevision = state.topology.revision;
  try {
    const topology = JSON.parse(await file.text());
    if (state.topology?.id !== destinationID || state.topology.revision !== destinationRevision) throw new Error("The open map changed while the backup was read; restore it again");
    if (!Array.isArray(topology.devices) || !Array.isArray(topology.links) || !Array.isArray(topology.vlans)) throw new Error("The selected file is not a topology backup");
    topology.id = state.topology.id;
    topology.createdAt = state.topology.createdAt;
    topology.organizationId = state.topology.organizationId;
    topology.organization = state.topology.organization;
    // The backup's revision is stale and its map-level links name the map it was exported from.
    topology.revision = state.topology.revision;
    for (const link of topology.documentationLinks || []) {
      if (link?.targetKind === "topology") link.targetId = state.topology.id;
    }
    await updateFrom(() => api.replaceTopology(topology), true, "Backup restored");
    canvas.fit();
  } catch (error) { showError(error); }
}

function keyboardShortcuts(event) {
  if (elements["repatch-dialog"].open || elements["rack-placement-dialog"].open) return;
  if (event.defaultPrevented || isFormField(event.target)) return;
  const key = event.key.toLowerCase();
  if ((event.ctrlKey || event.metaKey) && key === "z") { event.preventDefault(); event.shiftKey ? redo() : undo(); }
  if ((event.ctrlKey || event.metaKey) && key === "y") { event.preventDefault(); redo(); }
  if ((event.ctrlKey || event.metaKey) && key === "s") { event.preventDefault(); saveNow().catch(showError); }
  if (event.key === "Delete" || event.key === "Backspace") {
    if (state.selection?.type === "link") deleteLink(state.topology.links.find((link) => link.id === state.selection.id));
    if (state.selection?.type === "rack") deleteRack((state.topology.racks || []).find((rack) => rack.id === state.selection.id));
    if (state.selection?.type === "device") deleteDevice(state.topology.devices.find((device) => device.id === state.selection.id));
    if (state.selection?.type === "annotation") deleteAnnotation((state.topology.annotations || []).find((annotation) => annotation.id === state.selection.id));
  }
}

function setConnectionStatus(status) {
  elements["connection-status"].dataset.state = status;
  elements["connection-status"].querySelector("b").textContent = status === "online" ? "LIVE SYNC" : status === "offline" ? "RETRYING" : status === "deleted" ? "MAP DELETED" : "SYNCING";
  if (status === "deleted") toast("This map was deleted. Download a copy if you still need your changes.");
}

function toast(message) {
  notifications.push(message, "info");
}

function showError(error) {
  if (error.name === "EditorLockedError") { toast(error.message); return; }
  console.error(error);
  const message = error instanceof APIError ? error.message : error?.message || "Unexpected error";
  notifications.push(`ERROR · ${message}`, "error");
}

function requireEdit(capability) {
  if (editLock.allows(capability)) return true;
  toast(lockedEditMessage(capability));
  return false;
}

function isFormField(target) {
  return target instanceof HTMLInputElement || target instanceof HTMLSelectElement || target instanceof HTMLTextAreaElement || target instanceof HTMLButtonElement;
}

function mediaTypeOptions(selected) {
  const values = cableMediaTypes.includes(selected) || !selected ? cableMediaTypes : [selected, ...cableMediaTypes];
  return `${selected ? "" : '<option value="" selected>AUTO / UNSPECIFIED</option>'}${values.map((value) => `<option value="${escapeHTML(value)}" ${value === selected ? "selected" : ""}>${escapeHTML(value)}</option>`).join("")}`;
}
