import assert from "node:assert/strict";
import test from "node:test";

import { AppState, findPort } from "./static/js/state.js";

function topology() {
  return {
    id: "topology-1",
    racks: [{ id: "rack-1" }],
    devices: [{ id: "device-1", ports: [{ id: "port-1", label: "1" }] }],
    links: [{ id: "link-1" }],
    annotations: [{ id: "annotation-1" }],
  };
}

test("room collapse is a local view, survives refreshes, and resets for another map", () => {
  const state = new AppState();
  const source = { ...topology(), rooms: [{ id: "room", name: "Office" }] };
  state.setTopology(source);
  state.select("room", "room");
  state.setRoomCollapsed("room", true);
  assert.equal(state.history.length, 0);
  assert.deepEqual(state.topology, source);
  state.setTopology(source);
  assert.equal(state.collapsedRoomIDs.has("room"), true);
  assert.equal(state.selection.type, "room");
  state.commit(topology => { topology.rooms = []; });
  state.ensureSelection();
  assert.equal(state.selection, null);
  state.undo();
  assert.equal(state.topology.rooms.length, 1);
  state.setTopology({ ...source, id: "another-map" });
  assert.equal(state.collapsedRoomIDs.size, 0);
});

test("topology state clones inputs and reports typed changes", () => {
  const state = new AppState();
  const changes = [];
  state.addEventListener("change", (event) => changes.push(event.detail.kind));
  const source = topology();
  state.setTopology(source);
  source.devices[0].ports[0].label = "mutated outside state";
  assert.equal(state.topology.devices[0].ports[0].label, "1");

  state.select("device", "device-1");
  state.setAnalysis({ issues: [{ code: "warning" }], loops: [], stp: [] });
  state.setTrace(["link-1", "link-2"]);
  state.setRackFace("rack-1", "rear");
  state.setRackDualFace("rack-1", true);
  assert.deepEqual(changes, ["topology", "selection", "analysis", "trace", "rack-view", "rack-view"]);
  assert.deepEqual([...state.traceLinkIDs], ["link-1", "link-2"]);
  assert.equal(state.rackFace("rack-1"), "rear");
  assert.equal(state.isRackDualFace("rack-1"), true);
  state.setAnalysis(null);
  assert.deepEqual(state.analysis, { issues: [], loops: [], stp: [] });
  state.setTopology({ ...topology(), links: [] });
  assert.equal(state.traceLinkIDs.size, 0, "deleted links must leave trace view immediately");
  assert.equal(state.isRackDualFace("rack-1"), true, "live rack expansion remains session-local across refreshes");
  state.setTopology({ ...topology(), racks: [] });
  assert.equal(state.dualFaceRackIDs.size, 0, "deleted racks must leave dual-face view immediately");
  state.select("", "");
  assert.equal(state.selection, null);
});

test("dual-face rack view supports selected and all-rack expansion", () => {
  const state = new AppState();
  state.setTopology({ ...topology(), racks: [{ id: "rack-1" }, { id: "rack-2" }] });
  state.setRackDualFace("rack-1", true);
  state.setRackDualFace("rack-1", true);
  state.setRackDualFace("", true);
  assert.deepEqual([...state.dualFaceRackIDs], ["rack-1"]);
  state.setAllRacksDualFace(true);
  state.setAllRacksDualFace(true);
  assert.deepEqual([...state.dualFaceRackIDs], ["rack-1", "rack-2"]);
  state.setRackDualFace("rack-1", false);
  assert.deepEqual([...state.dualFaceRackIDs], ["rack-2"]);
  state.setAllRacksDualFace(false);
  assert.equal(state.dualFaceRackIDs.size, 0);
});

test("physical hardware panel views remain local and independent from rack mounting", () => {
  const state = new AppState();
  state.setTopology(topology());
  const changes = [];
  state.addEventListener("change", (event) => changes.push(event.detail.kind));
  const original = structuredClone(state.topology);
  assert.equal(state.deviceFaceplateFace("device-1"), "front");
  assert.equal(state.deviceFaceplateFace("device-1", "rear"), "rear");
  state.setDeviceFaceplateFace("device-1", "front");
  assert.equal(state.deviceFaceplateFace("device-1", "rear"), "front");
  state.setDeviceFaceplateFace("device-1", "rear");
  state.setDeviceFaceplateFace("device-1", "rear");
  state.setDeviceFaceplateFace("", "rear");
  assert.deepEqual(changes, ["device-view", "device-view"]);
  assert.equal(state.deviceFaceplateFace("device-1"), "rear");
  assert.equal(state.rackFace("rack-1"), "front");
  assert.deepEqual(state.topology, original);
  assert.equal(state.history.length, 0);
  state.setTopology(topology());
  assert.equal(state.deviceFaceplateFace("device-1"), "rear");
  state.setDeviceFaceplateFace("device-1", "unsupported");
  assert.equal(state.deviceFaceplateFace("device-1"), "front");
  state.setTopology({ ...topology(), devices: [] });
  assert.equal(state.deviceFaceplateFaces.size, 0);
});

test("racks auto-expand when both sides become visible, with session-local collapse", () => {
  const state = new AppState();
  const source = topology();
  Object.assign(source.devices[0], { rackId: "rack-1", rackUnit: 2, rackFace: "front" });
  state.setTopology(source);
  assert.equal(state.isRackDualFace("rack-1"), false);
  state.commit((map) => map.devices.push({ id: "rear-device", rackId: "rack-1", rackUnit: 4, rackFace: "rear", ports: [] }));
  assert.equal(state.isRackDualFace("rack-1"), true);
  state.setRackDualFace("rack-1", false);
  state.setTopology(state.topology);
  assert.equal(state.isRackDualFace("rack-1"), false, "refresh must respect manual collapse");
  state.undo();
  state.redo();
  assert.equal(state.isRackDualFace("rack-1"), true, "restoring the second side must reveal it");
  assert.equal(source.devices.length, 1, "view changes must not mutate the source map");
});

test("a server or explicit both-face device auto-expands its rack on load", () => {
  for (const properties of [{ category: "Server" }, { rackDisplay: "both" }]) {
    const state = new AppState();
    const source = topology();
    Object.assign(source.devices[0], { rackId: "rack-1", rackUnit: 2, ...properties });
    state.setTopology(source);
    assert.equal(state.isRackDualFace("rack-1"), true);
    state.setAllRacksDualFace(false);
    state.setTopology({ ...source, id: "another-map" });
    assert.equal(state.isRackDualFace("rack-1"), true, "a different map gets its own default view");
    state.setTopology({ ...source, devices: source.devices.map((item) => ({ ...item, rackDisplay: "mounted" })) });
    assert.equal(state.isRackDualFace("rack-1"), false);
  }
});

test("commit, undo, and redo preserve independent snapshots", () => {
  const state = new AppState();
  let mutationCalled = false;
  state.commit(() => { mutationCalled = true; });
  assert.equal(mutationCalled, false);
  assert.equal(state.undo(), false);
  assert.equal(state.redo(), false);

  state.setTopology(topology());
  state.commit((current) => { current.devices[0].name = "Updated"; });
  assert.equal(state.topology.devices[0].name, "Updated");
  assert.equal(state.undo(), true);
  assert.equal(state.topology.devices[0].name, undefined);
  assert.equal(state.redo(), true);
  assert.equal(state.topology.devices[0].name, "Updated");

  state.undo();
  state.commit((current) => { current.devices[0].name = "Alternative"; });
  assert.equal(state.redo(), false, "a fresh commit must discard the redo branch");

  for (let index = 0; index < 55; index += 1) {
    state.setTopology({ ...topology(), id: `topology-${index}` }, { remember: true });
  }
  assert.equal(state.history.length, 50);
});

test("a newer remote revision drops undo history, an echo or own write keeps it", () => {
  const state = new AppState();
  state.setTopology({ ...topology(), revision: 1 });
  state.commit((current) => { current.devices[0].name = "Moved"; });
  state.setTopology({ ...state.topology, revision: 2 }, { remember: true });
  state.setTopology({ ...state.topology }, { remote: true });
  assert.equal(state.history.length, 2, "an echo of the local revision keeps history");
  state.undo();
  state.setTopology({ ...state.topology, racks: [], revision: 3 }, { remote: true });
  assert.equal(state.history.length, 0);
  assert.equal(state.future.length, 0);
  assert.equal(state.undo(), false, "undo must not restore a snapshot without the remote edit");
});

test("selection survives only while its object exists", () => {
  const cases = [
    ["rack", "rack-1", (value) => { value.racks = []; }],
    ["device", "device-1", (value) => { value.devices = []; }],
    ["link", "link-1", (value) => { value.links = []; }],
    ["port", "port-1", (value) => { value.devices[0].ports = []; }],
    ["annotation", "annotation-1", (value) => { value.annotations = []; }],
    ["unknown", "missing", () => {}],
  ];
  for (const [type, id, remove] of cases) {
    const state = new AppState();
    state.setTopology(topology());
    state.select(type, id);
    const replacement = topology();
    remove(replacement);
    state.setTopology(replacement);
    assert.equal(state.selection, null, `${type} selection should be cleared`);
  }
});

test("findPort returns its owning device and tolerates missing data", () => {
  const value = topology();
  assert.deepEqual(findPort(value, "port-1"), { device: value.devices[0], port: value.devices[0].ports[0] });
  assert.equal(findPort(value, "missing"), null);
  assert.equal(findPort(null, "port-1"), null);
});
