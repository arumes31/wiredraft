// Regenerates the README screenshots and the 1080p usage GIF from the real UI:
// guest sign-in, a new map, a rack, catalog hardware mounted by right-clicking
// rack units, port-to-port cabling, and VLANs.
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
//      'ffmpeg -y -i .quality-data/readme-video/usage.webm -vf "setpts=PTS/2,fps=8,split[a][b];[a]palettegen=max_colors=128:stats_mode=diff[p];[b][p]paletteuse=dither=none:diff_mode=rectangle" -loop 0 assets/readme/usage.gif'
import { chromium } from "@playwright/test";
import { mkdir, readdir, readFile, rename, rm } from "node:fs/promises";
import { join } from "node:path";
import { RACK_HEADER_HEIGHT, RACK_UNIT_HEIGHT } from "../web/static/js/rack.js";

const baseURL = process.env.WIREDRAFT_URL || "http://127.0.0.1:41900";
const shots = "assets/readme/screenshots";
const videoDir = ".quality-data/readme-video";
const size = { width: 1920, height: 1080 };

await mkdir(shots, { recursive: true });
await rm(videoDir, { recursive: true, force: true });
const browser = await chromium.launch();
// Reduced motion stops ambient canvas animation so idle frames stay identical in the GIF.
const context = await browser.newContext({ viewport: size, colorScheme: "dark", reducedMotion: "reduce", recordVideo: { dir: videoDir, size } });
const page = await context.newPage();

// Serve the unminified app module so the script can reach the canvas engine
// for port coordinates; it imports the server's modules by their export names.
await page.route(/\/js\/app\.js(?:\?.*)?$/, async (route) => {
  const body = await readFile("web/static/js/app.js", "utf8");
  await route.fulfill({ contentType: "text/javascript", body: `${body}\nwindow.readmeMedia = { state, canvas };` });
});

// Headless video has no pointer; draw one that follows the mouse.
await page.addInitScript(() => {
  addEventListener("DOMContentLoaded", () => {
    const cursor = document.createElement("div");
    cursor.id = "readme-cursor";
    cursor.innerHTML = '<svg width="26" height="26" viewBox="0 0 24 24"><path d="M3 2l7 19 2.6-7.4L20 11z" fill="#fff" stroke="#000" stroke-width="1.4" stroke-linejoin="round"/></svg>';
    Object.assign(cursor.style, { position: "fixed", left: "0", top: "0", zIndex: "2147483647", pointerEvents: "none", transform: "translate(-3px,-2px)" });
    document.documentElement.append(cursor);
    const move = (event) => { cursor.style.left = `${event.clientX}px`; cursor.style.top = `${event.clientY}px`; };
    addEventListener("mousemove", move, true);
    // Top-layer dialogs and popovers cover normal z-index; re-append keeps the cursor above them.
    setInterval(() => { if (document.documentElement.lastElementChild !== cursor) document.documentElement.append(cursor); }, 100);
  });
});

const pause = (ms) => page.waitForTimeout(ms);
let pointer = { x: size.width / 2, y: size.height / 2 };
async function glide(x, y, steps = 8) {
  await page.mouse.move(x, y, { steps });
  pointer = { x, y };
}
async function clickOn(locator, offset) {
  await locator.scrollIntoViewIfNeeded();
  const box = await locator.boundingBox();
  await glide(box.x + (offset?.x ?? box.width / 2), box.y + (offset?.y ?? box.height / 2));
  await pause(120);
  await page.mouse.click(pointer.x, pointer.y);
}
async function typeInto(locator, text) {
  await clickOn(locator);
  await locator.fill("");
  await locator.pressSequentially(text, { delay: 35 });
}
async function still(name) {
  await page.evaluate(() => { document.getElementById("readme-cursor").style.visibility = "hidden"; });
  await page.screenshot({ path: join(shots, name) });
  await page.evaluate(() => { document.getElementById("readme-cursor").style.visibility = ""; });
}

// Sign in.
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
await clickOn(page.locator("#add-topology-button"));
const mapDialog = page.locator("#topology-dialog");
await typeInto(mapDialog.locator('[name="name"]'), "HQ SERVER ROOM");
await typeInto(mapDialog.locator('[name="location"]'), "Vienna · Floor 1");
await clickOn(mapDialog.locator('button[value="create"]'));
await page.locator("#topology-name").getByText("HQ SERVER ROOM").waitFor();
await clickOn(page.locator('[data-edit-mode="all"]'));
await pause(400);

// Place a rack.
await clickOn(page.locator("#add-rack-button"));
const rackDialog = page.locator("#rack-dialog");
await typeInto(rackDialog.locator('[name="name"]'), "RACK A01");
await rackDialog.locator('[name="heightU"]').selectOption("12");
await clickOn(rackDialog.locator('button[value="place"]'));
await page.waitForFunction(() => window.readmeMedia.state.topology.racks.length === 1);
await pause(500);

// Fit every visible rack face into the canvas below the edit-lock toolbar.
async function frameRack(fill = .9, top = 150) {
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
await frameRack();

async function rackUnitPoint(unit) {
  return page.evaluate(({ unit, header, unitHeight }) => {
    const { canvas } = window.readmeMedia;
    canvas.layoutScene();
    const box = canvas.rackBoxes[0];
    const rect = canvas.canvas.getBoundingClientRect();
    const world = { x: box.x + box.width / 2, y: box.y + header + (box.rack.heightU - unit + .5) * unitHeight };
    return { x: rect.x + canvas.camera.x + world.x * canvas.camera.zoom, y: rect.y + canvas.camera.y + world.y * canvas.camera.zoom };
  }, { unit, header: RACK_HEADER_HEIGHT, unitHeight: RACK_UNIT_HEIGHT });
}

// Fill the rack top-down with real catalog hardware.
const hardware = [
  { unit: 12, search: "FortiGate 100F", model: "FortiGate 100F", name: "FW-EDGE-01" },
  { unit: 11, search: "Aruba 6300M 48G", model: "CX 6300M 48G", name: "SW-CORE-01" },
  { unit: 10, search: "C9200L-24P", model: "Catalyst C9200L-24P-4X", name: "SW-ACCESS-01" },
  { unit: 8, search: "PowerEdge R650", model: "PowerEdge R650", name: "SRV-HV-01" },
  { unit: 6, search: "PowerEdge R750", model: "PowerEdge R750", name: "SRV-HV-02" },
  { unit: 2, search: "Smart-UPS", model: "Smart-UPS Network family", name: "UPS-A01" },
];
const escapeRegExp = (text) => text.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
const deviceDialog = page.locator("#device-dialog");
for (const [index, item] of hardware.entries()) {
  const point = await rackUnitPoint(item.unit);
  await glide(point.x, point.y);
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
  await pause(300);
}

// Show front and rear faces: server NICs are on the rear panel.
await clickOn(page.locator("#dual-face-all-button"));
await pause(500);
await frameRack();

async function portPoint(deviceName, portIndex) {
  return page.evaluate(({ deviceName, portIndex }) => {
    const { canvas, state } = window.readmeMedia;
    canvas.layoutScene();
    const device = state.topology.devices.find((candidate) => candidate.name === deviceName);
    // Index among ports drawn on the shown faces; server NICs may be rear-only.
    const box = device.ports.map((port) => canvas.portBoxByID.get(port.id)).filter(Boolean)[portIndex];
    if (!box) throw new Error(`${deviceName} port ${portIndex} is not visible`);
    const rect = canvas.canvas.getBoundingClientRect();
    return { x: rect.x + canvas.camera.x + box.centerX * canvas.camera.zoom, y: rect.y + canvas.camera.y + box.centerY * canvas.camera.zoom };
  }, { deviceName, portIndex });
}

// Cable the rack: firewall uplink, switch interconnect, server uplinks.
const cables = [
  ["FW-EDGE-01", 1, "SW-CORE-01", 0],
  ["SW-CORE-01", 1, "SW-ACCESS-01", 0],
  ["SW-CORE-01", 2, "SRV-HV-01", 0],
  ["SW-CORE-01", 3, "SRV-HV-02", 0],
  ["SW-ACCESS-01", 1, "SRV-HV-01", 1],
  ["SW-ACCESS-01", 2, "SRV-HV-02", 1],
];
for (const [index, [fromDevice, fromPort, toDevice, toPort]] of cables.entries()) {
  const from = await portPoint(fromDevice, fromPort);
  const to = await portPoint(toDevice, toPort);
  await glide(from.x, from.y);
  await page.mouse.down();
  await glide(to.x, to.y, 14);
  await page.mouse.up();
  await page.waitForFunction((count) => window.readmeMedia.state.topology.links.length === count, index + 1);
  await pause(300);
}
// Deselect by clicking empty canvas so the inspector shows the map.
await clickOn(page.locator("#diagram-canvas"), { x: 40, y: 900 });
await pause(1500);
await still("rack.png");

// VLAN matrix: add the networks this rack carries.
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

// Whole workspace: navigator, rack, minimap.
await frameRack(.6);
await pause(1500);
await still("workspace.png");

// Remove the demo map so reruns start from the same map count.
await page.evaluate(async () => {
  const { state } = window.readmeMedia;
  const { csrfToken } = await fetch("/api/v1/auth/status").then((response) => response.json());
  await fetch(`/api/v1/topologies/${encodeURIComponent(state.topology.id)}`, {
    method: "DELETE", headers: { "X-CSRF-Token": csrfToken, "If-Match": `"rev-${state.topology.revision}"` },
  });
});

await context.close();
await browser.close();
const [video] = await readdir(videoDir);
await rename(join(videoDir, video), join(videoDir, "usage.webm"));
console.log(`Screenshots in ${shots}; recording at ${videoDir}/usage.webm`);
