import { expect, test } from "@playwright/test";
import { enterGuestWorkspace, unlockEditor } from "./auth-helper.mjs";

test.beforeEach(async ({ page, request }) => {
  await enterGuestWorkspace(page, request);
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "online", { timeout: 15_000 });
});

// The server rejects guest photo uploads (403); the authenticated upload path is covered by the Go handler tests.
test("guest sessions see field photos without an upload form", async ({ page }, testInfo) => {
  await page.locator("#add-topology-button").click();
  const mapDialog = page.locator("#topology-dialog");
  await mapDialog.locator('[name="name"]').fill(`E2E ${testInfo.project.name.toUpperCase()} PHOTO MAP`);
  await mapDialog.locator('[name="location"]').fill("PHOTO LAB");
  await mapDialog.getByText("STARTER TOPOLOGY").click();
  await mapDialog.locator('button[value="create"]').click();
  await expect(mapDialog).not.toBeVisible();
  await unlockEditor(page);

  await page.locator('[data-tree-type="device"]').first().click();
  const photoSection = page.locator(".inspector-photos");
  await expect(photoSection).toBeVisible();
  await expect(photoSection.locator('input[name="photos"]')).toHaveCount(0);
  await expect(photoSection).toContainText("Sign in with an account to upload photos.");
});
