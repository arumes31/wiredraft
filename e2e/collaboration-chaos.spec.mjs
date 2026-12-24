import { expect, test } from "@playwright/test";

import { enterGuestWorkspace, unlockEditor } from "./auth-helper.mjs";

// A test that times out can no longer clean up through its page. A map left
// behind becomes the newest map, and so the default map of every later test.
const createdTopologyIDs = new Set();
test.afterEach(async ({ request }) => {
  if (!createdTopologyIDs.size) return;
  await request.post("/api/v1/auth/guest", { data: {} });
  const { csrfToken } = await request.get("/api/v1/auth/status").then((response) => response.json());
  for (const id of createdTopologyIDs) {
    const current = await request.get(`/api/v1/topologies/${id}`);
    if (current.ok()) {
      const { revision } = await current.json();
      await request.delete(`/api/v1/topologies/${id}`, { headers: { "X-CSRF-Token": csrfToken, "If-Match": `"rev-${revision}"` } });
    }
  }
  createdTopologyIDs.clear();
});

async function apiJSON(page, method, path, data, revision) {
  return page.evaluate(async ({ method, path, data, revision }) => {
    const authResponse = await fetch("/api/v1/auth/status");
    const auth = await authResponse.json();
    const headers = { "X-CSRF-Token": auth.csrfToken };
    if (data !== undefined) headers["Content-Type"] = "application/json";
    if (Number.isSafeInteger(revision)) headers["If-Match"] = `"rev-${revision}"`;
    const response = await fetch(path, {
      method,
      headers,
      body: data === undefined ? undefined : JSON.stringify(data),
    });
    const body = await response.json().catch(() => null);
    return { status: response.status, body };
  }, { method, path, data, revision });
}

function rack(name, positionX) {
  return {
    name,
    positionX,
    positionY: 120,
    heightU: 42,
    color: "#2c4b4e",
  };
}

async function openTopology(page, topology) {
  await page.reload();
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "online", { timeout: 15_000 });
  await page.locator("#topology-select").selectOption(topology.id);
  await expect(page.locator("#topology-name")).toHaveText(topology.name);
}

test("concurrent editors reject stale writes and resync after reconnect", async ({ browser, page }) => {
  await enterGuestWorkspace(page);
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "online", { timeout: 15_000 });

  const createdResult = await apiJSON(page, "POST", "/api/v1/topologies", {
    name: `CHAOS MULTI-EDITOR ${Date.now()}`,
    template: "blank",
  });
  expect(createdResult.status).toBe(201);
  const topology = createdResult.body;
  createdTopologyIDs.add(topology.id);

  const editorBContext = await browser.newContext({ colorScheme: "dark", reducedMotion: "reduce" });
  const editorB = await editorBContext.newPage();
  try {
    await openTopology(page, topology);
    await enterGuestWorkspace(editorB);
    await expect(editorB.locator("#connection-status")).toHaveAttribute("data-state", "online", { timeout: 15_000 });
    await editorB.locator("#topology-select").selectOption(topology.id);
    await expect(editorB.locator("#topology-name")).toHaveText(topology.name);

    const [snapshotA, snapshotB] = await Promise.all([
      apiJSON(page, "GET", `/api/v1/topologies/${topology.id}`),
      apiJSON(editorB, "GET", `/api/v1/topologies/${topology.id}`),
    ]);
    expect(snapshotA.status).toBe(200);
    expect(snapshotB.status).toBe(200);
    expect(snapshotA.body.revision).toBe(snapshotB.body.revision);

    const revision = snapshotA.body.revision;
    const writes = await Promise.all([
      apiJSON(page, "POST", `/api/v1/topologies/${topology.id}/racks`, rack("EDITOR A", 100), revision),
      apiJSON(editorB, "POST", `/api/v1/topologies/${topology.id}/racks`, rack("EDITOR B", 950), revision),
    ]);
    expect(writes.map((result) => result.status).sort()).toEqual([201, 409]);
    const conflict = writes.find((result) => result.status === 409);
    expect(conflict.body.currentRevision).toBe(revision + 1);
    await expect(page.locator("#rack-count")).toHaveText("1");
    await expect(editorB.locator("#rack-count")).toHaveText("1");

    const staleEditor = writes[0].status === 409 ? page : editorB;
    const afterRace = await apiJSON(staleEditor, "GET", `/api/v1/topologies/${topology.id}`);
    const retry = await apiJSON(
      staleEditor,
      "POST",
      `/api/v1/topologies/${topology.id}/racks`,
      rack("RETRIED EDIT", 1800),
      afterRace.body.revision,
    );
    expect(retry.status).toBe(201);
    await expect(page.locator("#rack-count")).toHaveText("2");
    await expect(editorB.locator("#rack-count")).toHaveText("2");

    let blockEvents = true;
    await editorB.route(/\/api\/v1\/topologies\/[^/]+\/events$/, (route) => {
      if (blockEvents) route.abort("failed");
      else route.continue();
    });
    await editorB.reload();
    await expect(editorB.locator("#connection-status")).toHaveAttribute("data-state", "offline", { timeout: 15_000 });
    const beforeOfflineWrite = await apiJSON(page, "GET", `/api/v1/topologies/${topology.id}`);
    const offlineWrite = await apiJSON(
      page,
      "POST",
      `/api/v1/topologies/${topology.id}/racks`,
      rack("MISSED WHILE OFFLINE", 2650),
      beforeOfflineWrite.body.revision,
    );
    expect(offlineWrite.status).toBe(201);
    await expect(page.locator("#rack-count")).toHaveText("3");

    blockEvents = false;
    await expect(editorB.locator("#connection-status")).toHaveAttribute("data-state", "online", { timeout: 30_000 });
    await expect(editorB.locator("#rack-count")).toHaveText("3", { timeout: 15_000 });
  } finally {
    const latest = await apiJSON(page, "GET", `/api/v1/topologies/${topology.id}`).catch(() => null);
    if (latest?.status === 200) {
      await apiJSON(page, "DELETE", `/api/v1/topologies/${topology.id}`, undefined, latest.body.revision).catch(() => {});
    }
    await editorBContext.close();
  }
});

test("undo after a colleague's edit does not erase that edit", async ({ browser, page }) => {
  await enterGuestWorkspace(page);
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "online", { timeout: 15_000 });
  const createdResult = await apiJSON(page, "POST", "/api/v1/topologies", { name: `CHAOS UNDO ${Date.now()}`, template: "demo" });
  expect(createdResult.status).toBe(201);
  const topology = createdResult.body;
  createdTopologyIDs.add(topology.id);

  const editorBContext = await browser.newContext({ colorScheme: "dark", reducedMotion: "reduce" });
  const editorB = await editorBContext.newPage();
  try {
    await openTopology(page, topology);
    await enterGuestWorkspace(editorB);
    await expect(editorB.locator("#connection-status")).toHaveAttribute("data-state", "online", { timeout: 15_000 });

    // Anna makes an undoable edit.
    await unlockEditor(page);
    await page.locator('[data-tree-type="device"]').first().click();
    page.once("dialog", (dialog) => dialog.accept());
    await page.locator("#delete-device").click();
    await expect(page.locator("#undo-button")).toBeEnabled();
    await expect.poll(async () => (await apiJSON(page, "GET", `/api/v1/topologies/${topology.id}`)).body.devices.length)
      .toBe(topology.devices.length - 1);

    // Ben adds a rack, which reaches Anna over live sync.
    const latest = await apiJSON(editorB, "GET", `/api/v1/topologies/${topology.id}`);
    const racks = (latest.body.racks || []).length;
    const added = await apiJSON(editorB, "POST", `/api/v1/topologies/${topology.id}/racks`, rack("BEN", 2400), latest.body.revision);
    expect(added.status).toBe(201);
    await expect(page.locator("#rack-count")).toHaveText(String(racks + 1));

    await expect(page.locator("#undo-button")).toBeDisabled();
    await page.keyboard.press("Control+z");
    const after = await apiJSON(page, "GET", `/api/v1/topologies/${topology.id}`);
    expect(after.body.racks.map((item) => item.name)).toContain("BEN");
    await expect(page.locator("#rack-count")).toHaveText(String(racks + 1));
  } finally {
    const latest = await apiJSON(page, "GET", `/api/v1/topologies/${topology.id}`).catch(() => null);
    if (latest?.status === 200) {
      await apiJSON(page, "DELETE", `/api/v1/topologies/${topology.id}`, undefined, latest.body.revision).catch(() => {});
    }
    await editorBContext.close();
  }
});

test("undo after a share refresh does not erase a colleague's edit", async ({ browser, page }) => {
  await enterGuestWorkspace(page);
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "online", { timeout: 15_000 });
  const createdResult = await apiJSON(page, "POST", "/api/v1/topologies", { name: `CHAOS SHARE UNDO ${Date.now()}`, template: "demo" });
  expect(createdResult.status).toBe(201);
  const topology = createdResult.body;
  createdTopologyIDs.add(topology.id);

  const editorBContext = await browser.newContext({ colorScheme: "dark", reducedMotion: "reduce" });
  const editorB = await editorBContext.newPage();
  try {
    // Anna has no live sync, so only her reload after the share write can bring Ben's edit in.
    await page.route(/\/api\/v1\/topologies\/[^/]+\/events$/, (route) => route.abort("failed"));
    await page.reload();
    await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "offline", { timeout: 15_000 });
    await page.locator("#topology-select").selectOption(topology.id);
    await expect(page.locator("#topology-name")).toHaveText(topology.name);
    await enterGuestWorkspace(editorB);

    await unlockEditor(page);
    await page.locator('[data-tree-type="device"]').first().click();
    page.once("dialog", (dialog) => dialog.accept());
    await page.locator("#delete-device").click();
    await expect(page.locator("#undo-button")).toBeEnabled();
    await expect.poll(async () => (await apiJSON(page, "GET", `/api/v1/topologies/${topology.id}`)).body.devices.length)
      .toBe(topology.devices.length - 1);

    // Ben's rack lands after Anna's share is stored and before she reloads the map.
    const racks = (topology.racks || []).length;
    await page.route(/\/api\/v1\/topologies\/[^/]+\/shares$/, async (route) => {
      if (route.request().method() !== "POST") return route.continue();
      const response = await route.fetch();
      const latest = await apiJSON(editorB, "GET", `/api/v1/topologies/${topology.id}`);
      const added = await apiJSON(editorB, "POST", `/api/v1/topologies/${topology.id}/racks`, rack("BEN", 2400), latest.body.revision);
      expect(added.status).toBe(201);
      await route.fulfill({ response });
    });
    await page.locator("#resources-button").click();
    const dialog = page.locator("#resources-dialog");
    await dialog.locator('#share-form [name="name"]').fill("Share undo");
    await dialog.getByRole("button", { name: "CREATE READ-ONLY LINK", exact: true }).click();
    await expect(dialog.locator("#share-list")).toContainText("SECRET SHOWN ONCE", { timeout: 15_000 });
    await expect(page.locator("#rack-count")).toHaveText(String(racks + 1));

    await expect(page.locator("#undo-button")).toBeDisabled();
    const after = await apiJSON(page, "GET", `/api/v1/topologies/${topology.id}`);
    expect(after.body.racks.map((item) => item.name)).toContain("BEN");
  } finally {
    const latest = await apiJSON(page, "GET", `/api/v1/topologies/${topology.id}`).catch(() => null);
    if (latest?.status === 200) {
      await apiJSON(page, "DELETE", `/api/v1/topologies/${topology.id}`, undefined, latest.body.revision).catch(() => {});
    }
    await editorBContext.close();
  }
});

test("undo stays available after creating and revoking a share alone", async ({ page }) => {
  await enterGuestWorkspace(page);
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "online", { timeout: 15_000 });
  const createdResult = await apiJSON(page, "POST", "/api/v1/topologies", { name: `SOLO SHARE UNDO ${Date.now()}`, template: "demo" });
  expect(createdResult.status).toBe(201);
  const topology = createdResult.body;
  createdTopologyIDs.add(topology.id);
  try {
    await openTopology(page, topology);
    await unlockEditor(page);
    await page.locator('[data-tree-type="device"]').first().click();
    page.once("dialog", (dialog) => dialog.accept());
    await page.locator("#delete-device").click();
    await expect(page.locator("#undo-button")).toBeEnabled();

    await page.locator("#resources-button").click();
    const dialog = page.locator("#resources-dialog");
    await dialog.locator('#share-form [name="name"]').fill("Solo share");
    await dialog.getByRole("button", { name: "CREATE READ-ONLY LINK", exact: true }).click();
    await expect(dialog.locator("#share-list")).toContainText("SECRET SHOWN ONCE", { timeout: 15_000 });
    await expect(dialog.locator('#share-form [name="name"]')).toHaveValue("");
    // The share's own live-sync echo must have arrived before history is checked.
    await expect.poll(() => page.evaluate(() => document.querySelector("#toast").textContent)).toContain("Read-only share created");
    await expect(page.locator("#undo-button")).toBeEnabled();

    await dialog.locator("[data-share-delete]").click();
    await expect(dialog.locator("#share-list")).toContainText("No active read-only shares.", { timeout: 15_000 });
    await expect(page.locator("#undo-button")).toBeEnabled();

    await page.keyboard.press("Escape");
    await page.locator("#undo-button").click();
    await expect.poll(async () => (await apiJSON(page, "GET", `/api/v1/topologies/${topology.id}`)).body.devices.length)
      .toBe(topology.devices.length);
  } finally {
    const latest = await apiJSON(page, "GET", `/api/v1/topologies/${topology.id}`).catch(() => null);
    if (latest?.status === 200) {
      await apiJSON(page, "DELETE", `/api/v1/topologies/${topology.id}`, undefined, latest.body.revision).catch(() => {});
    }
  }
});

test("undo after attaching a documentation link removes only that link", async ({ page }) => {
  await enterGuestWorkspace(page);
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "online", { timeout: 15_000 });
  const createdResult = await apiJSON(page, "POST", "/api/v1/topologies", { name: `CHAOS UNDO LINK ${Date.now()}`, template: "demo" });
  expect(createdResult.status).toBe(201);
  const topology = createdResult.body;
  createdTopologyIDs.add(topology.id);
  try {
    await openTopology(page, topology);
    await unlockEditor(page);
    // An undoable edit, then a write that goes straight to the server.
    await page.locator('[data-tree-type="device"]').first().click();
    page.once("dialog", (dialog) => dialog.accept());
    await page.locator("#delete-device").click();
    await expect.poll(async () => (await apiJSON(page, "GET", `/api/v1/topologies/${topology.id}`)).body.devices.length)
      .toBe(topology.devices.length - 1);
    await page.locator('[data-tree-type="device"]').first().click();
    await page.locator("#resources-button").click();
    const dialog = page.locator("#resources-dialog");
    await dialog.locator('#documentation-form [name="label"]').fill("Undo runbook");
    await dialog.locator('#documentation-form [name="url"]').fill("https://example.com/undo-runbook");
    await dialog.getByRole("button", { name: "ATTACH DOCUMENT", exact: true }).click();
    await expect(dialog.locator("#documentation-list")).toContainText("Undo runbook");
    await page.keyboard.press("Escape");
    await expect(dialog).not.toBeVisible();

    await page.locator("#undo-button").click();
    await expect.poll(async () => (await apiJSON(page, "GET", `/api/v1/topologies/${topology.id}`)).body.documentationLinks.length).toBe(0);
    // The earlier deletion is a separate step and stays applied.
    expect((await apiJSON(page, "GET", `/api/v1/topologies/${topology.id}`)).body.devices.length).toBe(topology.devices.length - 1);
  } finally {
    const latest = await apiJSON(page, "GET", `/api/v1/topologies/${topology.id}`).catch(() => null);
    if (latest?.status === 200) {
      await apiJSON(page, "DELETE", `/api/v1/topologies/${topology.id}`, undefined, latest.body.revision).catch(() => {});
    }
  }
});
