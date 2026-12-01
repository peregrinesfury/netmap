// Netmap web page. Plain JavaScript, no build step.
"use strict";

const TYPES = {
  internet: ["Internet", "☁"], router: ["Router / modem", "⇄"], firewall: ["Firewall", "▦"], switch: ["Switch", "≣"],
  ap: ["Wi-Fi access point", "◉"], server: ["Server", "▤"], vm: ["Virtual machine", "▢"], container: ["Container (LXC)", "▣"],
  pc: ["PC / laptop", "▭"], nas: ["NAS / storage", "▥"], tv: ["TV / streamer", "▬"], phone: ["Phone / tablet", "▯"],
  iot: ["Smart device", "◈"], printer: ["Printer", "⎙"], other: ["Other", "●"],
};
const SVC_KINDS = { web: "Web page", ssh: "SSH", rdp: "Remote Desktop", rustdesk: "RustDesk", vnc: "VNC", tcp: "Other port" };
const NODE_W = 200, NODE_H = 58;

let data = { settings: {}, devices: [], links: [] };
let status = {};
let selected = null;      // device id
let view = { x: 40, y: 40, k: 1 };
let linkFrom = null;      // device id while drawing a link
let linking = false;
let sortKey = "ip", sortDir = 1;
let lastClick = {};

// ---------- helpers ----------
const $ = (s, r = document) => r.querySelector(s);
const $$ = (s, r = document) => [...r.querySelectorAll(s)];
function h(tag, attrs = {}, ...kids) {
  const svg = ["svg", "g", "rect", "text", "line", "circle", "tspan", "title", "path"].includes(tag);
  const el = svg ? document.createElementNS("http://www.w3.org/2000/svg", tag) : document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v == null || v === false) continue;
    if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else if (k === "class") el.setAttribute("class", v);
    else if (k === "text") el.textContent = v;
    else el.setAttribute(k, v === true ? "" : v);
  }
  for (const c of kids.flat()) if (c != null && c !== false) el.append(c.nodeType ? c : document.createTextNode(String(c)));
  return el;
}
function toast(msg, bad) {
  const t = $("#toast");
  t.textContent = msg; t.className = "toast show" + (bad ? " bad" : "");
  clearTimeout(toast.t); toast.t = setTimeout(() => (t.className = "toast"), 2600);
}
async function api(method, path, body) {
  const opt = { method, headers: {} };
  if (body !== undefined) { opt.headers["Content-Type"] = "application/json"; opt.body = JSON.stringify(body); }
  const r = await fetch(path, opt);
  if (r.status === 401 && !path.startsWith("api/login") && !path.startsWith("api/setup")) { showLogin(false); throw new Error("Signed out"); }
  if (!r.ok) throw new Error((await r.text()).trim() || r.statusText);
  const ct = r.headers.get("Content-Type") || "";
  return ct.includes("json") ? r.json() : null;
}
const dev = (id) => data.devices.find((d) => d.id === id);
const maker = (d) => (d.mac && data.vendors && data.vendors[d.mac]) || "";
function portText(p) { return `${p.number}${p.to ? "-" + p.to : ""}/${p.proto}`; }
function ipKey(ip) { const p = (ip || "").split(".").map(Number); return p.length === 4 && p.every((n) => n >= 0) ? p.reduce((a, n) => a * 256 + n, 0) : Infinity; }
function copy(text) { navigator.clipboard?.writeText(text).then(() => toast("Copied"), () => toast(text)); }
function showPlanned() { return $("#showPlanned").checked; }
function visible(d) { return d.state !== "retired" && (showPlanned() || d.state === "live"); }
function matches(d, q) {
  if (!q) return true;
  q = q.toLowerCase();
  const hay = [d.name, d.ip, d.mac, maker(d), d.hostname, d.zone, d.model, d.location, d.notes, TYPES[d.type]?.[0],
    ...(d.ports || []).map((p) => portText(p) + " " + (p.name || "")), ...(d.services || []).map((s) => s.name + " " + (s.url || ""))]
    .join(" ").toLowerCase();
  return hay.includes(q);
}
function devState(d) {
  if (d.state !== "live") return "planned";
  if (!d.ip) return "unknown";
  return status[d.id]?.state || "unknown";
}

// ---------- sign in ----------
async function boot() {
  const a = await api("GET", "api/auth");
  if (!a.signedIn) return showLogin(a.setup);
  $("#login").classList.add("hidden");
  $("#app").classList.remove("hidden");
  await load();
  pollStatus();
  setInterval(pollStatus, 10000);
  pollUpdate();
  setInterval(pollUpdate, 5 * 60 * 1000);
}
function showLogin(setup) {
  $("#app").classList.add("hidden");
  $("#login").classList.remove("hidden");
  $("#loginHint").textContent = setup ? "Choose a password for Netmap (8 or more characters). You'll use it to sign in from any device." : "Sign in";
  $("#loginBtn").textContent = setup ? "Set password" : "Sign in";
  $("#loginPw2").classList.toggle("hidden", !setup);
  $("#loginPw2").required = setup;
  $("#loginPw").autocomplete = setup ? "new-password" : "current-password";
  $("#loginForm").dataset.setup = setup ? "1" : "";
  $("#loginPw").focus();
}
$("#loginForm").addEventListener("submit", async (e) => {
  e.preventDefault();
  const setup = !!e.target.dataset.setup;
  const pw = $("#loginPw").value;
  $("#loginErr").textContent = "";
  if (setup && pw !== $("#loginPw2").value) { $("#loginErr").textContent = "The two passwords don't match."; return; }
  try {
    await api("POST", setup ? "api/setup" : "api/login", { password: pw });
    $("#loginPw").value = $("#loginPw2").value = "";
    boot();
  } catch (err) { $("#loginErr").textContent = err.message; }
});
$("#logout").addEventListener("click", async () => { await api("POST", "api/logout"); location.reload(); });

// ---------- data ----------
async function load() {
  data = await api("GET", "api/data");
  render();
  fitView();
}
let saveTimer = null;
function save(now) {
  clearTimeout(saveTimer);
  const go = async () => {
    try {
      const out = await api("PUT", "api/data", data);
      data = out; render();
    } catch (err) { toast("Not saved: " + err.message, true); }
  };
  if (now) return go();
  saveTimer = setTimeout(go, 400);
}
async function pollStatus() {
  try { status = await api("GET", "api/status"); render(true); } catch (_) {}
}

// ---------- rendering ----------
function render(statusOnly) {
  $("#title").textContent = data.settings.title || "Netmap";
  document.title = data.settings.title || "Netmap";
  const live = data.devices.filter((d) => d.state === "live" && d.ip);
  const up = live.filter((d) => status[d.id]?.state === "up").length;
  const down = live.filter((d) => status[d.id]?.state === "down").length;
  const s = $("#summary"); s.textContent = "";
  s.append(h("b", { class: "up" }, up), " up · ", h("b", { class: "down" }, down), " down · ", data.devices.length, " devices");
  renderMap();
  if ($("#tab-inventory").classList.contains("on")) renderInventory();
  if (selected && !statusOnly) renderPanel();
  else if (selected) renderPanel(true);
}

function nodeCenter(d) { return [d.x + NODE_W / 2, d.y + NODE_H / 2]; }

function renderMap() {
  renderLinks();
  renderNodes();
  applyView();
}
function renderLinks() {
  const links = $("#links");
  links.textContent = "";
  for (const l of data.links) {
    const a = dev(l.from), b = dev(l.to);
    if (!a || !b || !visible(a) || !visible(b)) continue;
    if (l.planned && !showPlanned()) continue;
    const [x1, y1] = nodeCenter(a), [x2, y2] = nodeCenter(b);
    const g = h("g", { class: `link ${l.kind || "ethernet"}${l.planned ? " planned" : ""}` },
      h("line", { class: "vis", x1, y1, x2, y2 }),
      h("line", { class: "hit", x1, y1, x2, y2, onclick: () => editLink(l.id) }, h("title", { text: "Click to edit this link" })));
    if (l.label) g.append(h("text", { x: (x1 + x2) / 2, y: (y1 + y2) / 2 - 4, "text-anchor": "middle", text: l.label }));
    links.append(g);
  }
}
function renderNodes() {
  const q = $("#search").value.trim();
  const nodes = $("#nodes");
  nodes.textContent = "";
  for (const d of data.devices) {
    if (!visible(d)) continue;
    const st = devState(d);
    const pub = (d.ports || []).some((p) => p.public);
    const cls = ["node", d.state === "planned" && "planned", selected === d.id && "sel", linkFrom === d.id && "linkfrom",
      q && (matches(d, q) ? "match" : "dim")].filter(Boolean).join(" ");
    const g = h("g", { class: cls, transform: `translate(${d.x},${d.y})`, "data-id": d.id },
      h("rect", { class: "box", width: NODE_W, height: NODE_H, rx: 9 }),
      h("text", { class: "icon", x: 12, y: 25, text: (TYPES[d.type] || TYPES.other)[1] }),
      h("text", { x: 34, y: 23 }, trunc(d.name, 22)),
      h("text", { class: "sub", x: 34, y: 42 }, subLine(d)),
      h("circle", { class: st, cx: NODE_W - 13, cy: 14, r: 5.5 }),
      pub ? h("text", { class: "pub", x: NODE_W - 30, y: 50, text: "WAN" }) : null,
      h("title", { text: tooltip(d, st) }));
    g.addEventListener("pointerdown", (e) => startNodeDrag(e, d));
    nodes.append(g);
  }
}
// Second line of a box: the IP, or what's known about it when the name already is the IP.
function subLine(d) {
  if (!d.ip) return d.state === "planned" ? "planned" : "no IP";
  if (d.name !== d.ip) return d.ip;
  return trunc(maker(d) || d.mac || "unknown maker", 24);
}
function trunc(s, n) { return s.length > n ? s.slice(0, n - 1) + "…" : s; }
function tooltip(d, st) {
  const lines = [d.name, (TYPES[d.type] || TYPES.other)[0]];
  if (d.ip) lines.push("IP " + d.ip);
  if (d.mac) lines.push("MAC " + d.mac + (maker(d) ? " (" + maker(d) + ")" : ""));
  lines.push("Status: " + ({ up: "up", down: "down", unknown: "not checked", planned: "planned" }[st]));
  if (status[d.id]?.rttMs) lines.push(`Reply in ${status[d.id].rttMs.toFixed(1)} ms`);
  return lines.join("\n");
}
function applyView() { $("#viewport").setAttribute("transform", `translate(${view.x},${view.y}) scale(${view.k})`); }
function fitView() {
  const ds = data.devices.filter(visible);
  if (!ds.length) return;
  const svg = $("#map").getBoundingClientRect();
  const minX = Math.min(...ds.map((d) => d.x)), minY = Math.min(...ds.map((d) => d.y));
  const maxX = Math.max(...ds.map((d) => d.x + NODE_W)), maxY = Math.max(...ds.map((d) => d.y + NODE_H));
  const k = Math.min(1.4, Math.max(0.3, Math.min((svg.width - 60) / (maxX - minX || 1), (svg.height - 90) / (maxY - minY || 1))));
  view = { k, x: (svg.width - (maxX - minX) * k) / 2 - minX * k, y: 20 - minY * k + Math.max(0, (svg.height - 70 - (maxY - minY) * k) / 2) };
  applyView();
}
$("#fit").addEventListener("click", fitView);
$("#showPlanned").addEventListener("change", () => { $("#showPlanned2").checked = showPlanned(); render(); });
$("#showPlanned2").addEventListener("change", () => { $("#showPlanned").checked = $("#showPlanned2").checked; render(); });
$("#search").addEventListener("input", () => render());

// map interaction: drag nodes, pan, zoom
function toWorld(e) {
  const r = $("#map").getBoundingClientRect();
  return [(e.clientX - r.left - view.x) / view.k, (e.clientY - r.top - view.y) / view.k];
}
function startNodeDrag(e, d) {
  e.stopPropagation();
  if (linking) {
    if (!linkFrom) { linkFrom = d.id; renderMap(); $("#mapHint").textContent = `Now click the device to connect ${d.name} to.`; }
    else if (linkFrom !== d.id) {
      const l = { id: "", from: linkFrom, to: d.id, label: "", kind: "ethernet", planned: d.state === "planned" || dev(linkFrom).state === "planned" };
      data.links.push(l); linkFrom = null; setLinking(false); save(true).then(() => {
        const nl = data.links[data.links.length - 1]; if (nl) editLink(nl.id);
      });
    }
    return;
  }
  const [wx, wy] = toWorld(e);
  const off = [wx - d.x, wy - d.y];
  let moved = false;
  const g = e.currentTarget;
  g.setPointerCapture(e.pointerId);
  const move = (ev) => {
    const [x, y] = toWorld(ev);
    const nx = Math.round((x - off[0]) / 8) * 8, ny = Math.round((y - off[1]) / 8) * 8;
    if (nx !== d.x || ny !== d.y) { moved = true; d.x = nx; d.y = ny; g.setAttribute("transform", `translate(${nx},${ny})`); renderLinks(); }
  };
  const up = () => {
    g.removeEventListener("pointermove", move); g.removeEventListener("pointerup", up);
    if (moved) { save(); return; }
    const now = Date.now();
    if (lastClick.id === d.id && now - lastClick.t < 400) { lastClick = {}; editDevice(d.id); return; }
    lastClick = { id: d.id, t: now };
    select(d.id);
  };
  g.addEventListener("pointermove", move); g.addEventListener("pointerup", up);
}
(() => {
  const svg = $("#map");
  let pan = null;
  svg.addEventListener("pointerdown", (e) => {
    if (e.target.closest(".node") || e.target.closest(".link")) return;
    pan = { x: e.clientX, y: e.clientY, vx: view.x, vy: view.y, moved: false };
    svg.setPointerCapture(e.pointerId); svg.classList.add("panning");
  });
  svg.addEventListener("pointermove", (e) => {
    if (!pan) return;
    const dx = e.clientX - pan.x, dy = e.clientY - pan.y;
    if (Math.abs(dx) + Math.abs(dy) > 3) pan.moved = true;
    view.x = pan.vx + dx; view.y = pan.vy + dy; applyView();
  });
  svg.addEventListener("pointerup", () => {
    if (pan && !pan.moved) { select(null); if (linking) { linkFrom = null; setLinking(false); } }
    pan = null; svg.classList.remove("panning");
  });
  svg.addEventListener("wheel", (e) => {
    e.preventDefault();
    const r = svg.getBoundingClientRect();
    const mx = e.clientX - r.left, my = e.clientY - r.top;
    const k = Math.min(3, Math.max(0.2, view.k * (e.deltaY < 0 ? 1.12 : 1 / 1.12)));
    view.x = mx - ((mx - view.x) * k) / view.k; view.y = my - ((my - view.y) * k) / view.k; view.k = k; applyView();
  }, { passive: false });
})();
function setLinking(on) {
  linking = on; if (!on) linkFrom = null;
  $("#linkMode").classList.toggle("on", on);
  $("#map").classList.toggle("linking", on);
  $("#mapHint").textContent = on ? "Click the first device." : "Drag boxes to arrange. Drag the background to pan, scroll to zoom. Double-click a box to edit.";
  renderMap();
}
$("#linkMode").addEventListener("click", () => setLinking(!linking));
document.addEventListener("keydown", (e) => { if (e.key === "Escape" && linking) setLinking(false); });

// ---------- side panel ----------
function select(id) {
  selected = id;
  $("#panel").classList.toggle("hidden", !id);
  renderMap();
  if (id) renderPanel();
}
function connectButtons(d) {
  const wrap = h("div", { class: "connect" });
  (d.services || []).forEach((s, i) => {
    const ok = status[d.id]?.services?.[i];
    const dot = d.state === "live" && status[d.id] ? h("i", { class: "dot " + (ok ? "up" : "down") }) : null;
    wrap.append(h("button", { title: svcTitle(d, s), onclick: (e) => { e.stopPropagation(); connect(d, i); } },
      dot, h("span", { class: "k" }, SVC_KINDS[s.kind] ? s.kind : "?"), s.name || SVC_KINDS[s.kind]));
  });
  return wrap;
}
function svcTarget(d, s) {
  const host = s.host || d.ip;
  const port = s.port || { ssh: 22, rdp: 3389, vnc: 5900 }[s.kind] || 0;
  return [host, port];
}
function svcTitle(d, s) {
  const [host, port] = svcTarget(d, s);
  if (s.kind === "web") return s.url;
  if (s.kind === "rustdesk") return "RustDesk " + (s.url || host);
  return `${s.user ? s.user + "@" : ""}${host}${port ? ":" + port : ""}`;
}
function connect(d, i) {
  const s = d.services[i];
  const [host, port] = svcTarget(d, s);
  switch (s.kind) {
    case "web": window.open(s.url, "_blank", "noopener"); break;
    case "ssh": openTerminal(d, i); break;
    case "rdp": location.href = `api/rdp?device=${encodeURIComponent(d.id)}&svc=${i}`; toast("Opening the .rdp file starts Remote Desktop"); break;
    case "rustdesk": location.href = "rustdesk://" + encodeURIComponent(s.url || host); break;
    case "vnc": location.href = `vnc://${host}:${port}`; break;
    default: copy(`${host}:${port}`);
  }
}
function renderPanel() {
  const d = dev(selected);
  const p = $("#panel");
  if (!d) { select(null); return; }
  const st = devState(d), s = status[d.id];
  p.textContent = "";
  const parent = d.parent && dev(d.parent);
  const children = data.devices.filter((c) => c.parent === d.id);
  const kv = h("dl", { class: "kv" });
  const row = (k, v, mono) => { if (v) kv.append(h("dt", {}, k), h("dd", { class: mono ? "mono" : "" }, v)); };
  row("Type", (TYPES[d.type] || TYPES.other)[0]);
  row("Status", { up: `Up${s?.rttMs ? `, ${s.rttMs.toFixed(1)} ms` : ""}`, down: "Down" + (s?.lastUp && new Date(s.lastUp).getFullYear() > 2000 ? ` (last up ${new Date(s.lastUp).toLocaleString()})` : ""), unknown: d.ip ? "Not checked yet" : "No IP to check", planned: d.state === "retired" ? "Retired" : "Planned, not built yet" }[st]);
  row("IP", d.ip, true); row("MAC", d.mac, true); row("Maker", maker(d)); row("Hostname", d.hostname, true);
  row("Zone", d.zone); row("Model", d.model); row("Location", d.location);
  if (parent) kv.append(h("dt", {}, "Runs on"), h("dd", {}, h("a", { href: "#", onclick: (e) => { e.preventDefault(); select(parent.id); } }, parent.name)));
  if (children.length) kv.append(h("dt", {}, "Hosts"), h("dd", {}, ...children.map((c, i) => [i ? ", " : "", h("a", { href: "#", onclick: (e) => { e.preventDefault(); select(c.id); } }, c.name)])));
  if (s?.checked) row("Checked", new Date(s.checked).toLocaleTimeString());

  const ports = h("div", { class: "chips" });
  for (const pt of d.ports || []) {
    const open = s?.ports?.["tcp/" + pt.number];
    const cls = ["chip", pt.public && "pub", open === true && "open", open === false && "closed"].filter(Boolean).join(" ");
    ports.append(h("span", { class: cls, title: (pt.name || "") + (pt.public ? " · forwarded from the internet" : "") + (open === undefined ? "" : open ? " · open" : " · not answering") },
      portText(pt) + (pt.name ? " " + pt.name : "")));
  }
  const linksHere = data.links.filter((l) => l.from === d.id || l.to === d.id);
  p.append(
    h("button", { class: "close ghost", onclick: () => select(null) }, "✕"),
    h("h2", {}, h("i", { class: "dot " + (st === "planned" ? "" : st) }), d.name),
    connectButtons(d),
    kv,
    (d.ports || []).length ? h("div", {}, h("h3", {}, "Ports"), ports) : null,
    d.notes ? h("div", {}, h("h3", {}, "Notes"), h("div", { class: "notes" }, d.notes)) : null,
    linksHere.length ? h("div", {}, h("h3", {}, "Links"), ...linksHere.map((l) => {
      const o = dev(l.from === d.id ? l.to : l.from);
      return h("div", {}, h("a", { href: "#", onclick: (e) => { e.preventDefault(); editLink(l.id); } }, `${o?.name}${l.label ? " (" + l.label + ")" : ""}${l.planned ? ", planned" : ""}`));
    })) : null,
    h("div", { class: "row", style: "margin-top:14px" },
      h("button", { class: "primary", onclick: () => editDevice(d.id) }, "Edit"),
      h("button", { onclick: () => { setLinking(true); linkFrom = d.id; renderMap(); $("#mapHint").textContent = `Click the device to connect ${d.name} to.`; switchTab("map"); } }, "Draw link from here"),
      d.ip ? h("button", { onclick: () => copy(d.ip) }, "Copy IP") : null),
  );
}

// ---------- inventory ----------
function renderInventory() {
  const q = $("#search").value.trim();
  const t = $("#inv"); t.textContent = "";
  const cols = [["", "st"], ["Name", "name"], ["Type", "type"], ["IP", "ip"], ["MAC", "mac"], ["Maker", "maker"], ["Zone", "zone"], ["Runs on", "parent"], ["Ports", "ports"], ["Connect", null]];
  t.append(h("thead", {}, h("tr", {}, ...cols.map(([label, key]) => h("th", {
    onclick: key ? () => { sortDir = sortKey === key ? -sortDir : 1; sortKey = key; renderInventory(); } : null,
  }, label + (sortKey === key ? (sortDir > 0 ? " ▲" : " ▼") : ""))))));
  const val = (d, k) => k === "ip" ? ipKey(d.ip) : k === "st" ? devState(d) : k === "maker" ? maker(d).toLowerCase() : k === "parent" ? (dev(d.parent)?.name || "") : k === "ports" ? (d.ports || []).length : (d[k] || "").toLowerCase();
  const rows = data.devices.filter((d) => visible(d) && matches(d, q)).sort((a, b) => {
    const x = val(a, sortKey), y = val(b, sortKey);
    return (x < y ? -1 : x > y ? 1 : a.name.localeCompare(b.name)) * sortDir;
  });
  const tb = h("tbody");
  for (const d of rows) {
    const st = devState(d);
    tb.append(h("tr", { class: d.state, onclick: () => select(d.id) },
      h("td", {}, h("i", { class: "dot " + (st === "planned" ? "" : st), title: st })),
      h("td", {}, d.name),
      h("td", {}, (TYPES[d.type] || TYPES.other)[0]),
      h("td", { class: "mono" }, d.ip || ""),
      h("td", { class: "mono" }, d.mac || ""),
      h("td", {}, maker(d)),
      h("td", {}, d.zone || ""),
      h("td", {}, dev(d.parent)?.name || ""),
      h("td", {}, h("div", { class: "chips" }, ...(d.ports || []).map((p) => h("span", { class: "chip" + (p.public ? " pub" : ""), title: p.name || "" }, portText(p))))),
      h("td", {}, connectButtons(d))));
  }
  t.append(tb);
}

// ---------- tabs ----------
function switchTab(name) {
  $$("#tabs button").forEach((b) => b.classList.toggle("on", b.dataset.tab === name));
  $$(".tab").forEach((s) => s.classList.toggle("on", s.id === "tab-" + name));
  if (name === "inventory") renderInventory();
  if (name === "discover") initDiscover();
  if (name === "settings") initSettings();
  if (name === "map") renderMap();
}
$$("#tabs button").forEach((b) => b.addEventListener("click", () => switchTab(b.dataset.tab)));

// ---------- edit device ----------
function fillSelect(sel, opts, value) {
  sel.textContent = "";
  for (const [v, label] of opts) sel.append(h("option", { value: v, selected: v === value }, label));
}
function portRow(p = { number: "", proto: "tcp", name: "", public: false }) {
  return h("div", { class: "r port" },
    h("input", { type: "number", min: 1, max: 65535, placeholder: "Port", value: p.number || "", "data-f": "number" }),
    h("input", { type: "number", min: 1, max: 65535, placeholder: "to", value: p.to || "", "data-f": "to" }),
    (() => { const s = h("select", { "data-f": "proto" }); fillSelect(s, [["tcp", "TCP"], ["udp", "UDP"]], p.proto); return s; })(),
    h("input", { placeholder: "What it is", value: p.name || "", "data-f": "name" }),
    h("label", { class: "chk", title: "Forwarded from the internet" }, h("input", { type: "checkbox", "data-f": "public", checked: !!p.public }), "Public"),
    h("button", { type: "button", class: "small", onclick: (e) => e.target.closest(".r").remove() }, "✕"));
}
function svcRow(s = { kind: "web", name: "", url: "", host: "", port: "", user: "" }) {
  const kind = h("select", { "data-f": "kind" }); fillSelect(kind, Object.entries(SVC_KINDS), s.kind);
  return h("div", { class: "r svc" },
    kind,
    h("input", { placeholder: "Button label", value: s.name || "", "data-f": "name" }),
    h("input", { placeholder: "https://… or RustDesk ID", value: s.url || "", "data-f": "url" }),
    h("input", { placeholder: "Host (optional)", value: s.host || "", "data-f": "host" }),
    h("input", { type: "number", placeholder: "Port", value: s.port || "", "data-f": "port" }),
    h("input", { placeholder: "User", value: s.user || "", "data-f": "user" }),
    h("button", { type: "button", class: "small", onclick: (e) => e.target.closest(".r").remove() }, "✕"));
}
let editing = null;
function editDevice(id) {
  const d = id ? dev(id) : null;
  editing = id;
  const f = $("#editForm");
  $("#editTitle").textContent = d ? "Edit " + d.name : "New device";
  fillSelect(f.type, Object.entries(TYPES).map(([k, v]) => [k, v[0]]), d?.type || "server");
  fillSelect(f.parent, [["", "(nothing: it's a physical box)"], ...data.devices.filter((x) => x.id !== id).sort((a, b) => a.name.localeCompare(b.name)).map((x) => [x.id, x.name])], d?.parent || "");
  for (const k of ["name", "ip", "mac", "hostname", "zone", "model", "location", "notes"]) f[k].value = d?.[k] || "";
  f.state.value = d?.state || "live";
  $("#zoneList").textContent = "";
  [...new Set(data.devices.map((x) => x.zone).filter(Boolean))].forEach((z) => $("#zoneList").append(h("option", { value: z })));
  $("#portRows").textContent = ""; (d?.ports || []).forEach((p) => $("#portRows").append(portRow(p)));
  $("#svcRows").textContent = ""; (d?.services || []).forEach((s) => $("#svcRows").append(svcRow(s)));
  $("#delDevice").classList.toggle("hidden", !d);
  $("#editDlg").showModal();
}
$("#addPort").addEventListener("click", () => $("#portRows").append(portRow()));
$("#addSvc").addEventListener("click", () => $("#svcRows").append(svcRow()));
$("#cancelEdit").addEventListener("click", () => $("#editDlg").close());
$("#addDevice").addEventListener("click", () => editDevice(null));
$("#editForm").addEventListener("submit", (e) => {
  e.preventDefault();
  const f = e.target;
  const read = (row) => Object.fromEntries($$("[data-f]", row).map((i) => [i.dataset.f, i.type === "checkbox" ? i.checked : i.type === "number" ? Number(i.value) || 0 : i.value.trim()]));
  const ports = $$("#portRows .r").map(read).filter((p) => p.number);
  const services = $$("#svcRows .r").map(read).filter((s) => s.kind === "web" ? s.url : true);
  const fields = { name: f.name.value.trim(), type: f.type.value, state: f.state.value, ip: f.ip.value.trim(), mac: f.mac.value.trim(), hostname: f.hostname.value.trim(),
    zone: f.zone.value.trim(), parent: f.parent.value, model: f.model.value.trim(), location: f.location.value.trim(), notes: f.notes.value, ports, services };
  if (editing) Object.assign(dev(editing), fields);
  else {
    const r = $("#map").getBoundingClientRect();
    const d = { id: "", x: Math.round(((r.width / 2 - view.x) / view.k) / 8) * 8, y: Math.round(((r.height / 2 - view.y) / view.k) / 8) * 8, ...fields };
    data.devices.push(d);
  }
  $("#editDlg").close();
  const wasNew = !editing;
  save(true).then(() => { if (wasNew) select(data.devices[data.devices.length - 1]?.id); });
});
$("#delDevice").addEventListener("click", () => {
  const d = dev(editing);
  if (!d || !confirm(`Delete ${d.name}? Its links go too.`)) return;
  data.devices = data.devices.filter((x) => x.id !== editing);
  data.devices.forEach((x) => { if (x.parent === editing) x.parent = ""; });
  $("#editDlg").close(); select(null); save(true);
});

// ---------- links ----------
let editingLink = null;
function editLink(id) {
  const l = data.links.find((x) => x.id === id);
  if (!l) return;
  editingLink = id;
  const f = $("#linkForm");
  $("#linkEnds").textContent = `${dev(l.from)?.name} ↔ ${dev(l.to)?.name}`;
  f.label.value = l.label || ""; f.kind.value = l.kind || "ethernet"; f.planned.checked = !!l.planned;
  $("#linkDlg").showModal();
}
$("#linkForm").addEventListener("submit", (e) => {
  e.preventDefault();
  const l = data.links.find((x) => x.id === editingLink), f = e.target;
  Object.assign(l, { label: f.label.value.trim(), kind: f.kind.value, planned: f.planned.checked });
  $("#linkDlg").close(); save(true);
});
$("#cancelLink").addEventListener("click", () => $("#linkDlg").close());
$("#delLink").addEventListener("click", () => { data.links = data.links.filter((x) => x.id !== editingLink); $("#linkDlg").close(); save(true); });

// ---------- discover ----------
let discTimer = null;
function initDiscover() {
  if (!$("#scanSubnet").value) $("#scanSubnet").value = (data.settings.scanSubnets || [])[0] || "192.168.1.0/24";
  refreshDiscover();
}
$("#scanForm").addEventListener("submit", async (e) => {
  e.preventDefault();
  try { await api("POST", "api/discover", { subnet: $("#scanSubnet").value.trim() }); refreshDiscover(); }
  catch (err) { toast(err.message, true); }
});
async function refreshDiscover() {
  clearTimeout(discTimer);
  const s = await api("GET", "api/discover");
  $("#scanBtn").disabled = s.running;
  $("#scanBar").style.width = s.total ? `${(100 * s.done) / s.total}%` : "0";
  $("#scanProgress").textContent = s.running ? `Scanning ${s.subnet}: ${s.done} of ${s.total}…` :
    s.finished && s.subnet ? `Scanned ${s.subnet} at ${new Date(s.finished).toLocaleTimeString()}: ${s.found.length} found` : "";
  renderFound(s);
  if (s.running) discTimer = setTimeout(refreshDiscover, 1000);
}
function renderFound(s) {
  const t = $("#found"); t.textContent = "";
  const acts = $("#scanActions"); acts.textContent = "";
  if (!s.found?.length) return;
  const byIP = (ip) => data.devices.find((d) => d.ip === ip);
  const byMAC = (m) => m && data.devices.find((d) => d.mac && d.mac === m);
  const fillable = s.found.filter((f) => f.mac && byIP(f.ip) && byIP(f.ip).mac !== f.mac);
  if (fillable.length) acts.append(h("button", { class: "primary", onclick: () => {
    fillable.forEach((f) => (byIP(f.ip).mac = f.mac)); save(true).then(() => renderFound(s)); toast(`Filled in ${fillable.length} MAC address(es)`);
  } }, `Fill in ${fillable.length} MAC address${fillable.length > 1 ? "es" : ""} for known devices`));
  t.append(h("thead", {}, h("tr", {}, ...["IP", "MAC", "Maker", "Name", "Open ports", "In Netmap", ""].map((c) => h("th", {}, c)))));
  const tb = h("tbody");
  for (const f of s.found) {
    const known = byIP(f.ip), moved = !known && byMAC(f.mac);
    let what, act = null;
    if (known) {
      what = known.name + (f.mac && known.mac && known.mac !== f.mac ? " (MAC differs!)" : "");
      if (f.mac && known.mac !== f.mac) act = h("button", { class: "small", onclick: (e) => { e.stopPropagation(); known.mac = f.mac; save(true).then(() => renderFound(s)); } }, "Use this MAC");
    } else if (moved) {
      what = `${moved.name} has this MAC at ${moved.ip || "no IP"}`;
      act = h("button", { class: "small", onclick: (e) => { e.stopPropagation(); moved.ip = f.ip; save(true).then(() => renderFound(s)); } }, "Update its IP");
    } else {
      what = "New";
      act = h("button", { class: "small primary", onclick: (e) => { e.stopPropagation(); addFound(f); } }, "Add");
    }
    tb.append(h("tr", { onclick: () => known && select(known.id) },
      h("td", { class: "mono" }, f.ip), h("td", { class: "mono" }, f.mac || ""), h("td", {}, f.vendor || ""), h("td", {}, f.hostname || ""),
      h("td", {}, h("div", { class: "chips" }, ...(f.open || []).map((p) => h("span", { class: "chip" }, p)))),
      h("td", {}, what), h("td", {}, act)));
  }
  t.append(tb);
}
function guessFromPorts(open) {
  const has = (p) => open.includes(p);
  const services = [], ports = open.map((p) => ({ number: p, proto: "tcp", name: "" }));
  let type = "";
  if (has(8006)) { type = "server"; services.push({ kind: "web", name: "Proxmox", url: "" }); }
  if (has(8123)) { type = "vm"; services.push({ kind: "web", name: "Home Assistant", url: "" }); }
  if (has(3389)) { type = "pc"; services.push({ kind: "rdp", name: "Remote Desktop", port: 3389 }); }
  if (has(22)) services.push({ kind: "ssh", name: "SSH", port: 22, user: "" });
  if (has(443) && !services.some((s) => s.kind === "web")) services.push({ kind: "web", name: "Web admin", url: "" });
  else if (has(80) && !services.some((s) => s.kind === "web")) services.push({ kind: "web", name: "Web admin", url: "" });
  return { type: type || "other", services, ports };
}
function addFound(f) {
  const g = guessFromPorts(f.open || []);
  if (f.kind && g.type === "other") g.type = f.kind;
  const short = (f.vendor || "").replace(/ \(.*\)$/, "").split(" ").slice(0, 2).join(" ");
  const name = f.hostname ? f.hostname.split(".")[0] : `${short || "Device"} .${f.ip.split(".").pop()}`;
  for (const s of g.services) if (s.kind === "web") {
    const port = s.name === "Proxmox" ? 8006 : s.name === "Home Assistant" ? 8123 : (f.open.includes(443) ? 443 : 80);
    s.url = `${port === 80 || port === 8123 ? "http" : "https"}://${f.ip}${port === 80 || port === 443 ? "" : ":" + port}`;
  }
  const r = $("#map").getBoundingClientRect();
  data.devices.push({ id: "", name, type: g.type, state: "live", ip: f.ip, mac: f.mac || "", hostname: f.hostname || "",
    zone: "", parent: "", model: "", location: "", notes: "Found by Discover " + new Date().toLocaleDateString(), ports: g.ports, services: g.services,
    x: Math.round(((r.width / 2 - view.x) / view.k + Math.random() * 200) / 8) * 8, y: Math.round(((r.height / 2 - view.y) / view.k + Math.random() * 120) / 8) * 8 });
  save(true).then(() => { refreshDiscover(); toast("Added. Drag it into place on the map."); });
}

// ---------- settings ----------
async function initSettings() {
  pollUpdate();
  $("#setTitle").value = data.settings.title || "";
  $("#setSubnets").value = (data.settings.scanSubnets || []).join(", ");
  $("#setEvery").value = data.settings.checkSeconds || 60;
  try {
    const info = await api("GET", "api/info");
    $("#pubkey").value = info.publicKey || "(no key)";
    $("#about").textContent = `Netmap ${info.version} · running on ${info.os}`;
  } catch (_) {}
}
$("#setForm").addEventListener("submit", (e) => {
  e.preventDefault();
  data.settings.title = $("#setTitle").value.trim();
  data.settings.scanSubnets = $("#setSubnets").value.split(",").map((s) => s.trim()).filter(Boolean);
  data.settings.checkSeconds = Number($("#setEvery").value) || 60;
  save(true).then(() => toast("Saved"));
});
$("#copyKey").addEventListener("click", () => copy($("#pubkey").value));
$("#exportJson").addEventListener("click", () => {
  const blob = new Blob([JSON.stringify(data, null, 2)], { type: "application/json" });
  const a = h("a", { href: URL.createObjectURL(blob), download: `netmap-${new Date().toISOString().slice(0, 10)}.json` });
  document.body.append(a); a.click(); a.remove();
});
$("#importJson").addEventListener("change", async (e) => {
  const file = e.target.files[0]; e.target.value = "";
  if (!file) return;
  try {
    const d = JSON.parse(await file.text());
    if (!Array.isArray(d.devices)) throw new Error("no device list in that file");
    if (!confirm(`Replace everything with ${d.devices.length} devices from ${file.name}?`)) return;
    data = d; await save(true); fitView(); toast("Restored");
  } catch (err) { toast("Couldn't restore: " + err.message, true); }
});
$("#pwForm").addEventListener("submit", async (e) => {
  e.preventDefault();
  try { await api("POST", "api/password", { current: $("#pwCur").value, new: $("#pwNew").value }); $("#pwMsg").textContent = "Password changed. Other devices are signed out."; e.target.reset(); }
  catch (err) { $("#pwMsg").textContent = err.message; }
});

// ---------- SSH terminal ----------
let term = null, fit = null, sock = null, termCtx = null;
function openTerminal(d, i) {
  const s = d.services[i];
  termCtx = { d, i, trustKey: "" };
  const [host, port] = svcTarget(d, s);
  $("#termTitle").textContent = `SSH · ${d.name} (${host}${port !== 22 ? ":" + port : ""})`;
  $("#termUser").value = s.user || "";
  $("#termPw").value = "";
  $("#termLogin").classList.remove("hidden");
  $("#termBox").textContent = "";
  $("#termDlg").showModal();
  (s.user ? $("#termPw") : $("#termUser")).focus();
}
$("#termLogin").addEventListener("submit", (e) => { e.preventDefault(); startSSH(); });
function startSSH() {
  const { d, i } = termCtx;
  $("#termLogin").classList.add("hidden");
  $("#termBox").textContent = "";
  term = new Terminal({ cursorBlink: true, fontSize: 14, fontFamily: "ui-monospace, Consolas, Menlo, monospace", theme: { background: "#000000" } });
  fit = new FitAddon.FitAddon();
  term.loadAddon(fit); term.open($("#termBox")); fit.fit(); term.focus();
  const proto = location.protocol === "https:" ? "wss" : "ws";
  sock = new WebSocket(`${proto}://${location.host}${location.pathname.replace(/[^/]*$/, "")}api/terminal?device=${encodeURIComponent(d.id)}&svc=${i}`);
  sock.onopen = () => {
    sock.send(JSON.stringify({ user: $("#termUser").value.trim(), password: $("#termPw").value, cols: term.cols, rows: term.rows, trustKey: termCtx.trustKey }));
    $("#termPw").value = "";
  };
  sock.onmessage = (ev) => {
    const m = JSON.parse(ev.data);
    if (m.type === "data" || m.type === "info" || m.type === "closed") term.write(m.data);
    else if (m.type === "error") { term.write("\r\n\x1b[31m" + m.data + "\x1b[0m\r\n"); $("#termLogin").classList.remove("hidden"); }
    else if (m.type === "hostkey") {
      term.write(`\r\n\x1b[33mThis server's key has changed.\r\nBefore: ${m.old}\r\nNow:    ${m.new}\r\nThat's expected after a reinstall. Otherwise someone may be in the middle.\x1b[0m\r\n`);
      if (confirm("The server's SSH key changed (expected after a reinstall). Trust the new key and connect?")) { termCtx.trustKey = m.new; startSSH(); }
    }
  };
  sock.onclose = () => {};
  term.onData((t) => sock.readyState === 1 && sock.send(JSON.stringify({ type: "data", data: t })));
  term.onResize(({ cols, rows }) => sock.readyState === 1 && sock.send(JSON.stringify({ type: "resize", cols, rows })));
}
window.addEventListener("resize", () => { if (fit && $("#termDlg").open) fit.fit(); });
function closeTerminal() { try { sock?.close(); } catch (_) {} try { term?.dispose(); } catch (_) {} sock = term = fit = null; $("#termDlg").close(); }
$("#termClose").addEventListener("click", closeTerminal);
$("#termDlg").addEventListener("cancel", (e) => { e.preventDefault(); closeTerminal(); });

// ---------- updates ----------
let upd = null;
function showUpdate(s) {
  upd = s;
  $("#updateBtn").classList.toggle("hidden", !s.available);
  if (s.available) $("#updateBtn").textContent = "Update to " + s.available.version.replace(/^(\d+\.\d+\.\d+)-build\.(\d+)$/, "$1 (build $2)");
  $("#updTesting").checked = !!s.testing;
  $("#updTesting").disabled = !s.canUpdate;
  $("#updCheck").disabled = !s.canUpdate || !!s.busy;
  $("#updInstall").classList.toggle("hidden", !s.available);
  $("#updInstall").disabled = !!s.busy;
  $("#updRollback").classList.toggle("hidden", !s.hasPrevious);
  let msg = `You have Netmap ${s.current}. `;
  if (!s.canUpdate) msg += "This copy was built by hand, so it doesn't update itself.";
  else if (s.busy) msg += s.busy + "…";
  else if (s.error) msg += "Last check: " + s.error + ".";
  else if (s.available) msg += `Version ${s.available.version} is ready.`;
  else if (s.checked && new Date(s.checked).getFullYear() > 2000) msg += `It's up to date (checked ${new Date(s.checked).toLocaleString()}).`;
  else msg += "It checks for updates a minute after it starts, then every 6 hours.";
  $("#updStatus").textContent = msg;
  const notes = s.available?.notes?.trim();
  $("#updNotes").classList.toggle("hidden", !notes);
  $("#updNotes").textContent = notes || "";
}
async function pollUpdate() { try { showUpdate(await api("GET", "api/update")); } catch (_) {} }
$("#updateBtn").addEventListener("click", () => switchTab("settings"));
$("#updCheck").addEventListener("click", async () => {
  $("#updStatus").textContent = "Checking…";
  try { showUpdate(await api("POST", "api/update/check")); } catch (e) { toast(e.message, true); }
});
$("#updTesting").addEventListener("change", async (e) => {
  try { showUpdate(await api("POST", "api/update/testing", { testing: e.target.checked })); } catch (err) { toast(err.message, true); }
});
async function waitForRestart(from) {
  $("#updStatus").textContent = "Restarting Netmap…";
  for (let i = 0; i < 60; i++) {
    await new Promise((r) => setTimeout(r, 2000));
    try {
      const a = await (await fetch("api/auth")).json();
      if (a.version !== from) { location.reload(); return; }
    } catch (_) {}
  }
  $("#updStatus").textContent = "Netmap hasn't come back yet. Refresh the page in a minute.";
}
$("#updInstall").addEventListener("click", async () => {
  const from = upd?.current;
  $("#updInstall").disabled = true;
  $("#updStatus").textContent = "Downloading and checking the update…";
  try { await api("POST", "api/update/install"); waitForRestart(from); }
  catch (e) { $("#updInstall").disabled = false; $("#updStatus").textContent = "Couldn't update: " + e.message; }
});
$("#updRollback").addEventListener("click", async () => {
  if (!confirm("Go back to the version you had before the last update?")) return;
  const from = upd?.current;
  try { await api("POST", "api/update/rollback"); waitForRestart(from); } catch (e) { toast(e.message, true); }
});

boot().catch((e) => toast(e.message, true));
