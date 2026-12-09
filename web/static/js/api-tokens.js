import { escapeHTML } from "./escape-html.js";

/** Cards for the account's API tokens; a just-created secret is shown once on top. */
export function apiTokenCards(tokens, created = "") {
  const secret = created ? `<article class="resource-card share-created"><header><span>NEW TOKEN · COPY NOW</span><b>SECRET SHOWN ONCE</b></header><input readonly value="${escapeHTML(created)}"><footer><button type="button" data-token-copy="${escapeHTML(created)}">COPY TOKEN</button></footer></article>` : "";
  return secret + (tokens.length ? tokens.map((token) => `<article class="resource-card"><header><span>${escapeHTML(token.name)}</span><b>CREATED ${escapeHTML(new Date(token.createdAt).toLocaleDateString())}</b></header><footer><button type="button" class="danger" data-token-delete="${escapeHTML(token.id)}">REVOKE</button></footer></article>`).join("") : `<p class="resources-empty">No API tokens. Create one to connect an MCP client.</p>`);
}

/** Open the dialog where the signed-in account creates and revokes tokens for MCP clients. */
export async function showAPITokens(api, showError) {
  const dialog = document.getElementById("api-tokens-dialog");
  const list = document.getElementById("api-token-list");
  const form = document.getElementById("api-token-form");
  document.getElementById("mcp-endpoint").value = new URL("/mcp", location.origin).href;
  let tokens = [];
  const render = async (created) => {
    list.innerHTML = apiTokenCards(tokens, created); // show a new secret even if the refresh below fails
    tokens = await api.listAPITokens();
    list.innerHTML = apiTokenCards(tokens, created);
  };
  const submit = form.querySelector("button");
  form.onsubmit = (event) => {
    event.preventDefault();
    if (submit.disabled) return;
    submit.disabled = true; // a second click would create a second token and hide the first secret
    api.createAPIToken(String(new FormData(form).get("name")).trim())
      .then((token) => { form.reset(); return render(token.token); })
      .catch(showError).finally(() => { submit.disabled = false; });
  };
  list.onclick = (event) => {
    const copy = event.target.closest("[data-token-copy]")?.dataset.tokenCopy;
    const revoke = event.target.closest("[data-token-delete]")?.dataset.tokenDelete;
    if (copy) navigator.clipboard.writeText(copy).catch(showError);
    if (revoke && window.confirm("Revoke this token? Clients using it lose access at once.")) {
      api.deleteAPIToken(revoke).then(() => render()).catch(showError);
    }
  };
  await render();
  dialog.showModal();
}
