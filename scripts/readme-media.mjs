// Regenerates the README screenshots and the 1080p usage GIF from the real UI:
// guest sign-in, a new map, two racks filled from the hardware catalog, VLANs,
// a firewall HA cluster and switch stack, cabling through patch panels, port
// VLAN configuration, and a highlighted VLAN path trace.
//
// 1. Run a throwaway WireDraft with guest sign-in (never a production instance):
//      docker build -t wiredraft:readme .
//      docker network create wdreadme
//      docker run -d --name wdr-pg --network wdreadme -e POSTGRES_DB=wiredraft \
//        -e POSTGRES_USER=wiredraft -e POSTGRES_PASSWORD=readme postgres:17-alpine
//      docker run -d --name wdr-app --network wdreadme -p 127.0.0.1:41900:8080 \
//        --tmpfs /media:uid=65532,gid=65532 -e WIREDRAFT_MEDIA_DIR=/media \
//        -e PGHOST=wdr-pg -e PGUSER=wiredraft -e PGPASSWORD=readme -e PGSSLMODE=disable \
//        -e WIREDRAFT_ADMIN_PASSWORD=<12+ chars> -e WIREDRAFT_GUEST_ENABLED=true \
//        -e WIREDRAFT_COOKIE_SECURE=false wiredraft:readme
// 2. node scripts/readme-media.mjs            (WIREDRAFT_URL overrides the address)
// 3. docker run --rm -v "$PWD:/w" -w /w --entrypoint sh linuxserver/ffmpeg -c \
//      'ffmpeg -y -i .quality-data/readme-video/usage.webm -vf "setpts=PTS/2.5,fps=8,split[a][b];[a]palettegen=max_colors=128:stats_mode=diff[p];[b][p]paletteuse=dither=none:diff_mode=rectangle" -loop 0 usage-raw.gif'
//    then: gifsicle -O3 --lossy=80 usage-raw.gif -o assets/readme/usage.gif
import { chromium } from "@playwright/test";
import { mkdir, readdir, readFile, rename, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { RACK_HEADER_HEIGHT, RACK_UNIT_HEIGHT } from "../web/static/js/rack.js";

const baseURL = process.env.WIREDRAFT_URL || "http://127.0.0.1:41900";
const shots = "assets/readme/screenshots";
const videoDir = ".quality-data/readme-video";
const size = { width: 1920, height: 1080 };
// MEDIA_SCALE=2 records at 3840x2160 so a vertical 9:16 crop stays sharp (scripts/tiktok-video.py).
const scale = Number(process.env.MEDIA_SCALE || 1);

await mkdir(shots, { recursive: true });
await rm(videoDir, { recursive: true, force: true });
// Recording frames follow the forced device scale; the context option alone pads a CSS-sized frame.
const browser = await chromium.launch(scale > 1 ? { args: [`--force-device-scale-factor=${scale}`] } : {});
// Reduced motion stops ambient canvas animation so idle frames stay identical in the GIF.
const context = await browser.newContext({ viewport: size, colorScheme: "dark", reducedMotion: "reduce", bypassCSP: scale > 1,
  recordVideo: { dir: videoDir, size: { width: size.width * scale, height: size.height * scale } } });
const page = await context.newPage();
// Timeline for editing the recording: named steps and pointer positions, in seconds from video start.
const videoStart = Date.now();
const timeline = { marks: [], pointer: [], clicks: [], links: [] };
const now = () => (Date.now() - videoStart) / 1000;
async function logClick(label) {
  const modal = await page.evaluate(() => Boolean(document.querySelector("dialog[open]")));
  timeline.clicks.push({ t: now(), x: pointer.x, y: pointer.y, label, modal });
}
const mark = (name) => timeline.marks.push({ name, t: (Date.now() - videoStart) / 1000 });

// Serve the unminified app module so the script can reach the canvas engine
// for port coordinates; it imports the server's modules by their export names.
await page.route(/\/js\/app\.js(?:\?.*)?$/, async (route) => {
  const body = await readFile("web/static/js/app.js", "utf8");
  await route.fulfill({ contentType: "text/javascript", body: `${body}\nwindow.readmeMedia = { state, canvas };` });
});

// Headless video has no pointer; draw one that follows the mouse.
await page.addInitScript((videoMode) => {
  addEventListener("DOMContentLoaded", () => {
    if (videoMode) {
      // Social cut: blur catalog vendor and model text, and show a ring on every click.
      const style = document.createElement("style");
      style.textContent = `#device-model-filter, #device-search-panel, #device-vendor, #device-model, #catalog-profile-summary,
        .tree-device small, .switch-member-option small, .switch-system-member small, #inspector-content .inspector-title p,
        #inspector-content .metric-grid { filter: blur(7px) !important; }
        .readme-click { position: fixed; width: 44px; height: 44px; margin: -22px 0 0 -22px; border: 3px solid #42d9c8;
          border-radius: 50%; pointer-events: none; z-index: 2147483647; animation: readme-click .45s ease-out forwards; }
        @keyframes readme-click { from { transform: scale(.3); opacity: 1; } to { transform: scale(1.4); opacity: 0; } }`;
      document.head.append(style);
      addEventListener("mousedown", (event) => {
        const ring = document.createElement("div");
        ring.className = "readme-click";
        Object.assign(ring.style, { left: `${event.clientX}px`, top: `${event.clientY}px` });
        ([...document.querySelectorAll("dialog[open]")].findLast((dialog) => dialog.matches(":modal")) || document.documentElement).append(ring);
        setTimeout(() => ring.remove(), 500);
      }, true);
    }
    const cursor = document.createElement("div");
    cursor.id = "readme-cursor";
    cursor.innerHTML = '<svg width="26" height="26" viewBox="0 0 24 24"><path d="M3 2l7 19 2.6-7.4L20 11z" fill="#fff" stroke="#000" stroke-width="1.4" stroke-linejoin="round"/></svg>';
    Object.assign(cursor.style, { position: "fixed", left: "0", top: "0", zIndex: "2147483647", pointerEvents: "none", transform: "translate(-3px,-2px)" });
    document.documentElement.append(cursor);
    const move = (event) => { cursor.style.left = `${event.clientX}px`; cursor.style.top = `${event.clientY}px`; };
    addEventListener("mousemove", move, true);
    // Modal dialogs sit in the top layer above any z-index; host the cursor inside the open one.
    setInterval(() => {
      const host = [...document.querySelectorAll("dialog[open]")].findLast((dialog) => dialog.matches(":modal")) || document.documentElement;
      if (cursor.parentElement !== host || host.lastElementChild !== cursor) host.append(cursor);
    }, 50);
  });
}, scale > 1);

const pause = (ms) => page.waitForTimeout(ms);
let pointer = { x: size.width / 2, y: size.height / 2 };
async function glide(x, y, steps = 8) {
  if (scale > 1) {
    // Video take: ease in and out with small steps so the pointer glides instead of jumping.
    const from = pointer, distance = Math.hypot(x - from.x, y - from.y);
    const count = Math.max(12, Math.min(70, Math.round(distance / 10)));
    for (let i = 1; i <= count; i++) {
      const k = i / count, e = k < .5 ? 4 * k ** 3 : 1 - (-2 * k + 2) ** 3 / 2;
      await page.mouse.move(from.x + (x - from.x) * e, from.y + (y - from.y) * e);
    }
  } else {
    await page.mouse.move(x, y, { steps });
  }
  pointer = { x, y };
  const modal = await page.evaluate(() => Boolean(document.querySelector("dialog[open]")));
  timeline.pointer.push({ t: (Date.now() - videoStart) / 1000, x, y, modal });
}
async function clickOn(locator, offset) {
  await locator.scrollIntoViewIfNeeded();
  const box = await locator.boundingBox();
  await glide(box.x + (offset?.x ?? box.width / 2), box.y + (offset?.y ?? box.height / 2));
  await pause(120);
  await logClick(String(locator));
  await page.mouse.click(pointer.x, pointer.y);
}
async function typeInto(locator, text) {
  await clickOn(locator);
  await locator.fill("");
  await locator.pressSequentially(text, { delay: 35 });
}
async function still(name) {
  // Screenshots briefly resize the recorded frame; the high-resolution run is only for video.
  if (scale > 1) return;
  await page.evaluate(() => { document.getElementById("readme-cursor").style.visibility = "hidden"; });
  await page.screenshot({ path: join(shots, name) });
  await page.evaluate(() => { document.getElementById("readme-cursor").style.visibility = ""; });
}

// Sign in.
mark("signin");
await page.goto(`${baseURL}/login`);
await glide(size.width / 2, size.height / 2, 1);
await pause(1200);
await clickOn(page.locator("#guest-button"));
await page.waitForURL(/\/$/);
await page.locator("#loading-skeleton").waitFor({ state: "hidden" });
await page.waitForFunction(() => window.readmeMedia?.state.topology);
await pause(600);
await clickOn(page.locator('[data-edit-mode="all"]'));

// Create a blank map.
mark("map");
await clickOn(page.locator("#add-topology-button"));
const mapDialog = page.locator("#topology-dialog");
await typeInto(mapDialog.locator('[name="name"]'), "HQ SERVER ROOM");
await typeInto(mapDialog.locator('[name="location"]'), "Vienna · Floor 1");
await clickOn(mapDialog.locator('button[value="create"]'));
await page.locator("#topology-name").getByText("HQ SERVER ROOM").waitFor();
await clickOn(page.locator('[data-edit-mode="all"]'));
await pause(400);

// Place two racks: network gear and servers.
mark("racks");
for (const name of ["RACK A01", "RACK B01"]) {
  await clickOn(page.locator("#add-rack-button"));
  const rackDialog = page.locator("#rack-dialog");
  await typeInto(rackDialog.locator('[name="name"]'), name);
  await rackDialog.locator('[name="heightU"]').selectOption("12");
  await clickOn(rackDialog.locator('button[value="place"]'));
  await page.waitForFunction((name) => window.readmeMedia.state.topology.racks.some((rack) => rack.name === name), name);
  await pause(400);
}

// Fit every visible rack face into the canvas below the edit-lock toolbar.
async function frameRacks(fill = .94, top = 150) {
  await page.evaluate(({ fill, top }) => {
    const { canvas } = window.readmeMedia;
    canvas.layoutScene();
    const boxes = canvas.rackFaceBoxes?.length ? canvas.rackFaceBoxes : canvas.rackBoxes;
    const left = Math.min(...boxes.map((box) => box.x)), right = Math.max(...boxes.map((box) => box.x + box.width));
    const upper = Math.min(...boxes.map((box) => box.y)), lower = Math.max(...boxes.map((box) => box.y + box.height));
    const rect = canvas.canvas.getBoundingClientRect();
    const height = rect.height - top - 16;
    const zoom = Math.min(rect.width * fill / (right - left), height * fill / (lower - upper));
    canvas.camera = { zoom, x: rect.width / 2 - (left + right) / 2 * zoom, y: top + height / 2 - (upper + lower) / 2 * zoom };
    canvas.invalidate();
  }, { fill, top });
  await pause(400);
}
await frameRacks();

const toScreen = `(world) => { const { canvas } = window.readmeMedia; const rect = canvas.canvas.getBoundingClientRect();
  return { x: rect.x + canvas.camera.x + world.x * canvas.camera.zoom, y: rect.y + canvas.camera.y + world.y * canvas.camera.zoom }; }`;

async function rackUnitPoint(rackName, unit) {
  return page.evaluate(({ rackName, unit, header, unitHeight, toScreen }) => {
    const { canvas } = window.readmeMedia;
    canvas.layoutScene();
    const box = canvas.rackBoxes.find((candidate) => candidate.rack.name === rackName);
    return eval(toScreen)({ x: box.x + box.width / 2, y: box.y + header + (box.rack.heightU - unit + .5) * unitHeight });
  }, { rackName, unit, header: RACK_HEADER_HEIGHT, unitHeight: RACK_UNIT_HEIGHT, toScreen });
}

// Fill both racks with real catalog hardware by right-clicking rack units.
mark("fill");
const hardware = [
  { rack: "RACK A01", unit: 12, search: "FortiGate 100F", model: "FortiGate 100F", name: "FW-EDGE-01" },
  { rack: "RACK A01", unit: 11, search: "FortiGate 100F", model: "FortiGate 100F", name: "FW-EDGE-02" },
  { rack: "RACK A01", unit: 9, search: "Aruba 6300M 48G", model: "CX 6300M 48G", name: "SW-CORE-01" },
  { rack: "RACK A01", unit: 8, search: "Aruba 6300M 48G", model: "CX 6300M 48G", name: "SW-CORE-02" },
  { rack: "RACK B01", unit: 10, search: "PowerEdge R650", model: "PowerEdge R650", name: "SRV-HV-01" },
  { rack: "RACK B01", unit: 7, search: "PowerEdge R750", model: "PowerEdge R750", name: "SRV-HV-02" },
  { rack: "RACK B01", unit: 2, search: "Smart-UPS", model: "Smart-UPS Network family", name: "UPS-B01" },
];
const escapeRegExp = (text) => text.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
const deviceDialog = page.locator("#device-dialog");
for (const [index, item] of hardware.entries()) {
  const point = await rackUnitPoint(item.rack, item.unit);
  await glide(point.x, point.y);
  await logClick("rack-slot");
  await page.mouse.click(point.x, point.y, { button: "right" });
  await clickOn(page.locator("#add-device-here-button"));
  await deviceDialog.waitFor();
  await typeInto(deviceDialog.locator('[name="filter"]'), item.search);
  await clickOn(deviceDialog.getByRole("list", { name: "Matching devices" }).getByRole("button", { name: new RegExp(escapeRegExp(item.model)) }).first());
  await deviceDialog.locator('[name="name"]').fill(item.name);
  if (index === 0) {
    await pause(400);
    await still("hardware-catalog.png");
  }
  await clickOn(deviceDialog.locator('button[value="install"]'));
  await page.waitForFunction((count) => window.readmeMedia.state.topology.devices.length === count, index + 1);
  await page.keyboard.press("Escape");
  await pause(250);
}

// Patch panels come from their own dialog; drag each onto its rack unit.
mark("panels");
for (const [rack, unit, name] of [["RACK A01", 6, "PP-A01"], ["RACK B01", 12, "PP-B01"]]) {
  const count = await page.evaluate(() => window.readmeMedia.state.topology.devices.length);
  await clickOn(page.locator("#add-patch-panel-button"));
  const panelDialog = page.locator("#patch-panel-dialog");
  await typeInto(panelDialog.locator('[name="name"]'), name);
  await panelDialog.locator('[name="model"]').selectOption("Cat6 copper panel 24");
  await pause(400);
  await clickOn(panelDialog.locator('button[value="install"]'));
  await page.waitForFunction((count) => window.readmeMedia.state.topology.devices.length > count, count);
  await pause(400);
  await frameRacks(.94);
  const from = await page.evaluate(({ name, toScreen }) => {
    const { canvas, state } = window.readmeMedia;
    canvas.layoutScene();
    const id = state.topology.devices.find((device) => device.name === name).id;
    const box = canvas.deviceRectangles().find((candidate) => candidate.device.id === id);
    return eval(toScreen)({ x: box.x + 12, y: box.y + box.height / 2 });
  }, { name, toScreen });
  const to = await rackUnitPoint(rack, unit);
  await glide(from.x, from.y);
  await page.mouse.down();
  await glide(to.x, to.y, 20);
  await pause(300);
  await page.mouse.up();
  await page.waitForFunction((name) => window.readmeMedia.state.topology.devices.find((device) => device.name === name).rackId, name);
  await pause(500);
}
await frameRacks();

// VLAN matrix: add the networks the racks carry.
mark("vlans");
await clickOn(page.locator("#vlan-button"));
const vlanDialog = page.locator("#vlan-modal");
await vlanDialog.waitFor();
for (const [id, name, color, description] of [
  ["10", "Management", "#f2b84b", "Switch, iDRAC and UPS management"],
  ["20", "Servers", "#5ab0ff", "Hypervisor uplinks"],
  ["30", "Users", "#9b7bff", "Office access ports"],
]) {
  await typeInto(vlanDialog.locator("[name=id]"), id);
  await typeInto(vlanDialog.locator("[name=name]"), name);
  await vlanDialog.locator("[name=colorHex]").fill(color);
  await vlanDialog.locator("[name=description]").fill(description);
  await clickOn(vlanDialog.getByRole("button", { name: "ADD NETWORK" }));
  await page.waitForFunction((id) => window.readmeMedia.state.topology.vlans.some((vlan) => vlan.id === Number(id)), id);
}
await pause(800);
await still("vlan-matrix.png");
await clickOn(vlanDialog.getByRole("button", { name: "DONE" }));

const deviceID = (name) => page.evaluate((name) => window.readmeMedia.state.topology.devices.find((device) => device.name === name).id, name);
async function selectDevice(name) {
  const point = await page.evaluate(({ name, toScreen }) => {
    const { canvas, state } = window.readmeMedia;
    canvas.layoutScene();
    const id = state.topology.devices.find((device) => device.name === name).id;
    const box = canvas.deviceRectangles().find((candidate) => candidate.device.id === id);
    return eval(toScreen)({ x: box.x + 12, y: box.y + box.height / 2 });
  }, { name, toScreen });
  await glide(point.x, point.y);
  await page.mouse.click(point.x, point.y);
  await page.waitForFunction((name) => {
    const { state } = window.readmeMedia;
    return state.selection?.type === "device" && state.topology.devices.find((device) => device.id === state.selection.id)?.name === name;
  }, name);
  await pause(400);
}

// Firewall HA cluster and switch stack.
mark("cluster");
await selectDevice("FW-EDGE-01");
await clickOn(page.locator("#create-firewall-cluster"));
const clusterDialog = page.locator("#firewall-cluster-dialog");
await typeInto(clusterDialog.locator('[name="name"]'), "FW-EDGE-HA");
await clickOn(clusterDialog.locator(`input[name="deviceId"][value="${await deviceID("FW-EDGE-02")}"]`));
await pause(500);
await clickOn(clusterDialog.locator('button[value="save"]'));
await clusterDialog.waitFor({ state: "hidden" });
await pause(900);

await selectDevice("SW-CORE-01");
mark("stack");
await clickOn(page.locator("#create-switch-system"));
const stackDialog = page.locator("#switch-system-dialog");
await typeInto(stackDialog.locator('[name="name"]'), "CORE-VSF");
await clickOn(stackDialog.locator(`input[name="deviceId"][value="${await deviceID("SW-CORE-02")}"]`));
await pause(500);
await clickOn(stackDialog.locator('button[value="save"]'));
await stackDialog.waitFor({ state: "hidden" });
await pause(900);

// Show front and rear faces: server NICs are on the rear panel.
mark("dualface");
await clickOn(page.locator("#dual-face-all-button"));
await pause(500);
await frameRacks();

async function portPoint(deviceName, portIndex) {
  return page.evaluate(({ deviceName, portIndex, toScreen }) => {
    const { canvas, state } = window.readmeMedia;
    canvas.layoutScene();
    const device = state.topology.devices.find((candidate) => candidate.name === deviceName);
    // Index among ports drawn on the shown faces; server NICs may be rear-only.
    const box = device.ports.map((port) => canvas.portBoxByID.get(port.id)).filter(Boolean)[portIndex];
    if (!box) throw new Error(`${deviceName} port ${portIndex} is not visible`);
    return eval(toScreen)({ x: box.centerX, y: box.centerY });
  }, { deviceName, portIndex, toScreen });
}
async function cable(fromDevice, fromPort, toDevice, toPort) {
  const count = await page.evaluate(() => window.readmeMedia.state.topology.links.length);
  const from = await portPoint(fromDevice, fromPort);
  const to = await portPoint(toDevice, toPort);
  await glide(from.x, from.y);
  await page.mouse.down();
  await glide(to.x, to.y, 14);
  await page.mouse.up();
  await page.waitForFunction((count) => window.readmeMedia.state.topology.links.length > count, count);
  timeline.links.push({ t: now(), x: to.x, y: to.y, fromX: from.x, fromY: from.y });
  await pause(300);
}

// Firewall uplinks, stack link, and switch-to-panel patch cords.
mark("cabling");
await cable("FW-EDGE-01", 1, "SW-CORE-01", 0);
await cable("FW-EDGE-02", 1, "SW-CORE-02", 0);
await cable("SW-CORE-01", 46, "SW-CORE-02", 46);
await cable("SW-CORE-01", 2, "PP-A01", 0);
await cable("SW-CORE-02", 2, "PP-A01", 1);

// Permanent links between the panels' rear terminations.
mark("panelmap");
await clickOn(page.locator("#patch-panel-map-button"));
const mapPanels = page.locator("#patch-panel-map-dialog");
await mapPanels.waitFor();
await mapPanels.locator('[name="sourceDeviceId"]').selectOption(await deviceID("PP-A01"));
await mapPanels.locator('[name="targetDeviceId"]').selectOption(await deviceID("PP-B01"));
await typeInto(mapPanels.locator('[name="sourceEnd"]'), "6");
await typeInto(mapPanels.locator('[name="rearChannelName"]'), "A01-B01 TRUNK");
await pause(800);
await clickOn(page.locator("#create-patch-map-button"));
await mapPanels.waitFor({ state: "hidden" });
await pause(800);

// Panel B to the server NICs.
mark("servercables");
await cable("PP-B01", 0, "SRV-HV-01", 0);
await cable("PP-B01", 1, "SRV-HV-02", 0);

// Configure switch ports: firewall uplink as a trunk, server-facing port in VLAN 20.
async function configurePort(deviceName, portIndex, mode, nativeVlan, tagged = []) {
  const point = await portPoint(deviceName, portIndex);
  await glide(point.x, point.y);
  await page.mouse.click(point.x, point.y);
  const form = page.locator("#port-inspector-form");
  await form.waitFor();
  await clickOn(form.locator(`input[name="mode"][value="${mode}"]`).locator(".."));
  await form.locator('[name="nativeVlan"]').selectOption(String(nativeVlan));
  for (const id of tagged) await clickOn(form.locator(`input[type="checkbox"][value="${id}"]`));
  await pause(400);
  const portID = await page.evaluate(() => window.readmeMedia.state.selection.id);
  const saved = page.waitForResponse((response) => response.request().method() === "PUT" && response.url().includes("/ports/") && response.ok());
  await clickOn(form.getByRole("button", { name: "APPLY PORT CONFIG" }));
  await saved;
  // The inspector re-renders from the saved topology; continue only once it shows the new VLAN.
  await page.waitForFunction(({ portID, nativeVlan }) => window.readmeMedia.state.topology.devices
    .flatMap((device) => device.ports).find((port) => port.id === portID)?.nativeVlan === nativeVlan, { portID, nativeVlan });
  await pause(500);
}
mark("ports");
await configurePort("SW-CORE-01", 0, "Trunk", 1, [10, 20, 30]);
await configurePort("SW-CORE-01", 2, "Access", 20);
await configurePort("SRV-HV-01", 0, "Access", 20);

// Deselect, then capture the cabled racks.
mark("cabled");
await clickOn(page.locator("#diagram-canvas"), { x: 40, y: 900 });
await pause(1500);
await still("rack.png");

// Trace VLAN 20 from the core switch through both panels to the server.
mark("trace");
await clickOn(page.locator("#trace-button"));
const traceDialog = page.locator("#trace-dialog");
await traceDialog.waitFor();
const [traceSource, traceTarget] = await page.evaluate(() => {
  const { state } = window.readmeMedia;
  const sw = state.topology.devices.find((device) => device.name === "SW-CORE-01");
  const server = state.topology.devices.find((device) => device.name === "SRV-HV-01");
  const linked = (device) => device.ports.find((port) => state.topology.links.some((link) => link.sourcePortId === port.id || link.targetPortId === port.id) && port.mode === "Access")
    || device.ports.find((port) => state.topology.links.some((link) => link.sourcePortId === port.id || link.targetPortId === port.id));
  return [linked(sw).id, linked(server).id];
});
await traceDialog.locator('[name="source"]').selectOption(traceSource);
await traceDialog.locator('[name="target"]').selectOption(traceTarget);
await traceDialog.locator('[name="vlan"]').selectOption("20");
await pause(600);
await clickOn(traceDialog.locator('button[value="trace"]'));
await traceDialog.waitFor({ state: "hidden" });
mark("traced");
await glide(size.width - 60, size.height - 60);
await pause(2500);
await still("trace.png");

// Whole workspace: navigator, racks, minimap.
mark("workspace");
await frameRacks(.7);
await pause(1500);
await still("workspace.png");

// Remove the demo map so reruns start from the same map count.
mark("end");
await page.evaluate(async () => {
  const { state } = window.readmeMedia;
  const { csrfToken } = await fetch("/api/v1/auth/status").then((response) => response.json());
  const response = await fetch(`/api/v1/topologies/${encodeURIComponent(state.topology.id)}`, {
    method: "DELETE", headers: { "X-CSRF-Token": csrfToken, "If-Match": `"rev-${state.topology.revision}"` },
  });
  if (!response.ok) throw new Error(`Deleting the demo map failed: HTTP ${response.status}`);
});

await context.close();
await browser.close();
await writeFile(join(videoDir, "timeline.json"), JSON.stringify(timeline));
const [video] = (await readdir(videoDir)).filter((name) => name.endsWith(".webm"));
await rename(join(videoDir, video), join(videoDir, "usage.webm"));
console.log(`Screenshots in ${shots}; recording at ${videoDir}/usage.webm`);
