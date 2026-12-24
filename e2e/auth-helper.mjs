import { expect } from "@playwright/test";

export async function unlockEditor(page) {
  await expect(page.locator("#loading-skeleton")).toBeHidden();
  await page.locator('[data-edit-mode="all"]').click();
  await expect(page.locator("#editor-lock")).toHaveAttribute("data-mode", "all");
}

/**
 * Open the login page. Playwright's Firefox driver sometimes misses the end of
 * this navigation: the page is loaded and works, but goto and every locator
 * keep waiting for it. Navigating again recovers, so retry instead of letting
 * the whole test time out.
 */
export async function openLogin(page) {
  for (let attempt = 1; ; attempt++) {
    try {
      await page.goto("/login", { timeout: 8_000 });
      return;
    } catch (error) {
      if (attempt === 3) throw error;
    }
  }
}

export async function enterGuestWorkspace(page, request) {
  if (request) {
    const response = await request.post("/api/v1/auth/guest", { data: {} });
    expect(response.ok()).toBe(true);
  }
  await openLogin(page);
  await expect(page.locator("#guest-button")).toBeVisible();
  await page.locator("#guest-button").click();
  await page.waitForURL(/\/$/);
}
