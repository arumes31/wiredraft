import assert from "node:assert/strict";
import test from "node:test";
import { apiTokenCards } from "./static/js/api-tokens.js";

test("API token cards escape names and show a new secret once", () => {
  const html = apiTokenCards([{ id: "t1", name: "<img onerror=x>", createdAt: "2026-12-09T10:00:00Z" }], "wd_secret");
  assert.ok(!html.includes("<img"));
  assert.ok(html.includes('data-token-copy="wd_secret"') && html.includes('data-token-delete="t1"'));
  assert.ok(apiTokenCards([]).includes("No API tokens"));
});
