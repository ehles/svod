// svod serve UI: live plan tree, page details, push over SSE.
"use strict";

const $ = (id) => document.getElementById(id);
let currentRel = null;
let lastCounts = { create: 0, update: 0, move: 0, noop: 0, prune: 0 };

// ---------------------------------------------------------------- plan tree

async function fetchPlan() {
  const res = await fetch("/api/plan");
  const plan = await res.json();
  if (plan.error) { $("target").textContent = plan.error; return; }
  $("target").textContent = plan.target;
  const c = plan.counts;
  lastCounts = c;
  $("counts").innerHTML =
    `<b>${c.create}</b> to create · <b>${c.update}</b> to update · ` +
    `<b>${c.move}</b> to move · <b>${c.noop}</b> unchanged` +
    (c.prune ? ` · <b>${c.prune}</b> to prune` : "");
  renderTree(plan.tree);
  renderPrunes(plan.prunes);
  renderWarnings(plan.warnings);
  $("push").disabled = !plan.pushReady || plan.pushing;
  if (currentRel) selectNode(currentRel, false);
}

function renderTree(node) {
  const root = $("tree");
  root.innerHTML = "";
  root.appendChild(nodeEl(node, true));
}

function nodeEl(n, isRoot) {
  const li = document.createElement("li");
  li.appendChild(rowEl(n, isRoot));
  if (n.children && n.children.length) {
    const ul = document.createElement("ul");
    for (const c of n.children) ul.appendChild(nodeEl(c, false));
    li.appendChild(ul);
  }
  return li;
}

function rowEl(n, isRoot) {
  const div = document.createElement("div");
  div.className = `node kind-${n.kind}`;
  div.dataset.rel = n.rel;
  const icon = { create: "+", update: "~", move: ">", ok: "=", none: "?" }[n.kind] || "?";
  let inner = `<span class="icon">${icon}</span><span class="t">${esc(n.title)}</span>`;
  if (n.reason) inner += `<span class="r">${esc(n.reason)}</span>`;
  for (const a of n.attach || []) inner += `<span class="a">⏻ ${esc(a)}</span>`;
  div.innerHTML = inner;
  div.onclick = () => selectNode(n.rel, true);
  return div;
}

function selectNode(rel, scroll) {
  currentRel = rel;
  document.querySelectorAll(".node").forEach((el) => el.classList.toggle("selected", el.dataset.rel === rel));
  fetchPage(rel);
}

function renderPrunes(prunes) {
  const el = $("prunes");
  if (!prunes || !prunes.length) { el.innerHTML = ""; return; }
  let html = `<div class="t">${prunes.length} prune candidates (enable prune in the push dialog):</div>`;
  for (const p of prunes) html += `<div>− ${esc(p.rel)} (page ${esc(p.pageId)})</div>`;
  el.innerHTML = html;
}

function renderWarnings(warnings) {
  $("warnings").textContent = (warnings || []).join("\n") || "—";
}

// ------------------------------------------------------------------ details

async function fetchPage(rel) {
  const res = await fetch(`/api/page?rel=${encodeURIComponent(rel)}`);
  const page = await res.json();
  if (page.error) return;
  $("details-empty").hidden = true;
  $("details").hidden = false;
  $("d-title").textContent = page.title;
  $("d-rel").textContent = page.source || page.rel;
  const conf = $("d-conf");
  if (page.confluence) { conf.hidden = false; conf.href = page.confluence; } else { conf.hidden = true; }
  $("tab-preview").innerHTML = previewHTML(page.storage, page.rel);
  $("tab-markdown").textContent = page.markdown || "(auto-listing page: no source file)";
  $("tab-storage").textContent = page.storage;
  const atts = page.attachments || [];
  $("d-attach").textContent = atts.length
    ? "attachments: " + atts.map((a) => `${a.name} (${a.sha})`).join(", ")
    : "";
}

// previewHTML approximates the storage format in the browser: macros
// become reasonable HTML, everything else is already plain XHTML.
function previewHTML(storage, rel) {
  let s = storage;
  // code macro -> pre
  s = s.replace(/<ac:structured-macro ac:name="code"[^>]*>.*?<ac:parameter ac:name="language">(.*?)<\/ac:parameter><ac:plain-text-body><!\[CDATA\[([\s\S]*?)\]\]><\/ac:plain-text-body><\/ac:structured-macro>/g,
    (_, lang, code) => `<pre><code>${esc(code)}</code></pre>`);
  // panel macros (info/tip/note/warning)
  s = s.replace(/<ac:structured-macro ac:name="(info|tip|note|warning)"[^>]*><ac:rich-text-body>([\s\S]*?)<\/ac:rich-text-body><\/ac:structured-macro>/g,
    (_, kind, body) => `<div class="panel-macro m-${kind}">${body}</div>`);
  // expand macro
  s = s.replace(/<ac:structured-macro ac:name="expand"[^>]*><ac:parameter ac:name="title">(.*?)<\/ac:parameter><ac:rich-text-body>([\s\S]*?)<\/ac:rich-text-body><\/ac:structured-macro>/g,
    (_, title, body) => `<details><summary>${title}</summary>${body}</details>`);
  // toc macro
  s = s.replace(/<ac:structured-macro ac:name="toc"[^>]*\/>/g, "");
  // task list
  s = s.replace(/<ac:task-list>([\s\S]*?)<\/ac:task-list>/g, (_, tasks) => {
    let html = "<ul>";
    let id = 1;
    for (const m of tasks.matchAll(/<ac:task>.*?<ac:task-status>(\w+)<\/ac:task-status><ac:task-body>([\s\S]*?)<\/ac:task-body><\/ac:task>/g)) {
      const checked = m[1] === "complete" ? " checked" : "";
      html += `<li><input type="checkbox" disabled${checked}> ${m[2]}</li>`;
      id++;
    }
    return html + "</ul>";
  });
  // page links: text body only (target pages are not fetchable)
  s = s.replace(/<ac:link>.*?<ri:page ri:content-title="(.*?)"\/>.*?<ac:plain-text-link-body><!\[CDATA\[([\s\S]*?)\]\]><\/ac:plain-text-link-body><\/ac:link>/g,
    (_, title, body) => `<span class="plink" title="${esc(title)}">${body}</span>`);
  // attachment links
  s = s.replace(/<ac:link><ri:attachment ri:filename="(.*?)"\/><ac:plain-text-link-body><!\[CDATA\[([\s\S]*?)\]\]><\/ac:plain-text-link-body><\/ac:link>/g,
    (_, name, body) => `<a href="/api/attachment?rel=${encodeURIComponent(rel)}&name=${encodeURIComponent(name)}">${body}</a>`);
  // images: serve from the local docs tree
  s = s.replace(/<ac:image[^>]*><ri:attachment ri:filename="(.*?)"\/><\/ac:image>/g,
    (_, name) => `<img src="/api/attachment?rel=${encodeURIComponent(rel)}&name=${encodeURIComponent(name)}" alt="${esc(name)}">`);
  s = s.replace(/<ac:image[^>]*\/>/g, `<span class="dim">[image]</span>`);
  return s;
}

function esc(s) {
  return String(s).replace(/[&<>"']/g, (ch) => ({
    "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;",
  }[ch]));
}

// --------------------------------------------------------------------- tabs

$("tabs").addEventListener("click", (e) => {
  const btn = e.target.closest("button");
  if (!btn) return;
  document.querySelectorAll("#tabs button").forEach((b) => b.classList.toggle("active", b === btn));
  for (const t of ["preview", "markdown", "storage"]) $(`tab-${t}`).hidden = t !== btn.dataset.tab;
});

// --------------------------------------------------------------------- push

$("replan").onclick = fetchPlan;

$("push").onclick = () => {
  const c = lastCounts;
  const parts = [];
  if (c.create) parts.push(`${c.create} to create`);
  if (c.update) parts.push(`${c.update} to update`);
  if (c.move) parts.push(`${c.move} to move`);
  if (c.prune) parts.push(`${c.prune} to prune`);
  if (!parts.length) parts.push(`${c.noop} unchanged pages`);
  $("m-summary").textContent = `— ${parts.join(", ")}`;
  $("modal").hidden = false;
};
$("m-cancel").onclick = () => { $("modal").hidden = true; };
$("m-go").onclick = async () => {
  $("modal").hidden = true;
  $("log").textContent = "";
  $("push").disabled = true;
  const res = await fetch("/api/push", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      prune: $("m-prune").checked,
      pruneDelete: $("m-prune-delete").checked,
      adopt: $("m-adopt").checked,
    }),
  });
  const body = await res.json();
  if (!res.ok) appendLog(body.error || "push failed", "err");
};

function appendLog(line, cls) {
  const div = document.createElement("div");
  if (cls) div.className = cls;
  div.textContent = line;
  $("log").appendChild(div);
  $("bottom-pane").scrollTop = $("bottom-pane").scrollHeight;
}

// ---------------------------------------------------------------------- SSE

const es = new EventSource("/api/events");
es.addEventListener("log", (e) => appendLog(JSON.parse(e.data)));
es.addEventListener("error", (e) => {
  if (e.data) appendLog(JSON.parse(e.data), "err");
  fetchPlan();
});
es.addEventListener("done", (e) => {
  appendLog("✓ " + JSON.parse(e.data), "done");
  fetchPlan();
});

fetchPlan();
