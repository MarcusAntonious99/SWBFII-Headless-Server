// The web GUI. It only calls the API; every permission is checked there, and
// the checks here just hide what an account can't use.

const app = document.getElementById("app");
const toastBox = document.getElementById("toast");
const dialog = document.getElementById("dialog");

let me = null;
let page = "";
let timer = 0;
let generation = 0; // guards against a slow answer drawing over a newer page

// ---- helpers ----

// h builds an element. Text always goes in as text, never as HTML, because
// player names come from strangers.
function h(tag, props, ...children) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(props || {})) {
    if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else if (k === "class") el.className = v;
    else if (k in el && k !== "list") el[k] = v;
    else if (v !== false && v != null) el.setAttribute(k, v);
  }
  el.append(...children.flat(9).filter((c) => c != null && c !== false));
  return el;
}

async function api(method, path, body) {
  const res = await fetch("/api" + path, {
    method,
    headers: { "X-SWBF": "1" },
    body: body === undefined ? undefined : JSON.stringify(body),
  }).catch(() => { throw new Error("Can't reach the server."); });
  const data = await res.json().catch(() => ({}));
  if (res.status === 401 && me) { me = null; start(); }
  if (!res.ok) throw new Error(data.error || res.statusText);
  return data;
}

let toastTimer;
function toast(text, error) {
  toastBox.textContent = text;
  toastBox.className = error ? "error" : "";
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { toastBox.textContent = ""; }, error ? 7000 : 2500);
}

// act runs a change, reports it and redraws.
async function act(method, path, body, ok = "Done") {
  try {
    const r = await api(method, path, body);
    toast(r?.message || ok);
    return true;
  } catch (e) {
    toast(e.message, true);
    return false;
  } finally {
    draw();
  }
}

const can = (p) => me.perms[p];
const btn = (label, onclick, cls = "") => h("button", { type: "button", class: cls, onclick }, label);
const small = (label, onclick, cls = "") => btn(label, onclick, "small " + cls);
const when = (t) => new Date(t * 1000).toLocaleString();
const kd = (n) => n.toFixed(2);

function table(heads, rows, empty) {
  if (!rows.length) return h("p", { class: "muted" }, empty);
  const cell = (tag, c, i) => h(tag, { class: heads[i]?.startsWith?.("#") ? "num" : heads[i] === "" ? "acts" : "" }, c);
  return h("div", { class: "scroll" }, h("table", {},
    h("thead", {}, h("tr", {}, heads.map((t, i) => cell("th", t.replace("#", ""), i)))),
    h("tbody", {}, rows.map((r) => h("tr", {}, r.map((c, i) => cell("td", c, i)))))));
}

const section = (title, actions, ...body) =>
  h("section", {}, h("div", { class: "head" }, h("h2", {}, title), h("div", { class: "row" }, actions)), body);

const field = (label, input, hint) => h("label", {}, h("span", {}, label), input, hint && h("small", { class: "muted" }, hint));
const check = (label, input) => h("label", { class: "check" }, input, label);

function form(fields, submit, label, extra) {
  return h("form", {
    class: "stack",
    onsubmit: (e) => { e.preventDefault(); submit(Object.fromEntries(new FormData(e.target)), e.target); },
  }, fields, h("div", { class: "row" }, h("button", { class: "main" }, label), extra));
}

function openDialog(title, text, fields, label, submit) {
  dialog.replaceChildren(h("h2", {}, title), text && h("p", { class: "muted" }, text),
    form(fields, (v) => { dialog.close(); submit(v); }, label, btn("Cancel", () => dialog.close())));
  dialog.showModal();
}

const confirmThen = (title, text, label, f) => openDialog(title, text, [], label, f);

// ---- login ----

async function start() {
  clearInterval(timer);
  try {
    me = await api("GET", "/me");
    if (location.hash === "") location.hash = "overview";
    layout();
  } catch {
    me = null;
    loginPage();
  }
}

async function loginPage() {
  let setup = { needed: false };
  try { setup = await api("GET", "/setup"); } catch (e) { toast(e.message, true); }
  const enter = async (v) => {
    if (setup.needed && v.password !== v.again) return toast("The passwords differ.", true);
    try {
      await api("POST", setup.needed ? "/setup" : "/login", { name: v.name, password: v.password });
      start();
    } catch (e) { toast(e.message, true); }
  };
  app.replaceChildren(h("div", { class: "login" }, h("section", {},
    h("h2", {}, setup.needed ? "Create the admin account" : "Battlefront II server"),
    setup.needed && h("p", { class: "muted" }, "This server has no accounts yet. The first one is an admin with every permission."),
    form([
      field("Account", h("input", { name: "name", required: true, autocomplete: "username", autofocus: true })),
      field("Password", h("input", { name: "password", type: "password", required: true, minLength: setup.needed ? 8 : 0, autocomplete: setup.needed ? "new-password" : "current-password" })),
      setup.needed && field("Password again", h("input", { name: "again", type: "password", required: true, autocomplete: "new-password" })),
    ], enter, setup.needed ? "Create account" : "Log in"))));
}

// ---- layout ----

const pages = {
  overview: { title: "Overview", show: () => true, view: overview, live: true },
  livemap: { title: "Live map", show: () => can("maps.current"), view: liveMapPage, live: true, every: 1000 },
  maps: { title: "Maps", show: () => can("maps.view"), view: mapsPage, live: true },
  players: { title: "Players", show: () => can("players.kick") || can("players.block") || can("players.grant") || can("players.kill"), view: playersPage, live: true },
  stats: { title: "Stats", show: () => can("stats.own") || can("stats.others"), view: statsPage },
  settings: { title: "Server settings", show: () => can("server.control"), view: settingsPage },
  accounts: { title: "Accounts", show: () => can("accounts.manage"), view: accountsPage },
  logs: { title: "Logs", show: () => can("logs.view"), view: logsPage, live: true },
  backups: { title: "Backups", show: () => can("backups.manage"), view: backupsPage },
  me: { title: "My account", show: () => true, view: mePage },
};

function layout() {
  page = location.hash.slice(1);
  if (!pages[page]?.show()) page = "overview";
  app.replaceChildren(
    h("header", {}, h("h1", {}, "Battlefront II server"), h("span", { id: "state" }),
      h("div", { class: "who" }, h("span", { class: "muted" }, `${me.name} (${me.tier})`),
        btn("Log out", async () => { await api("POST", "/logout").catch(() => {}); me = null; start(); }))),
    h("nav", {}, Object.entries(pages).filter(([, p]) => p.show()).map(([k, p]) =>
      h("a", { href: "#" + k, "aria-current": k === page ? "page" : null }, p.title))),
    h("main", {}));
  draw();
  clearInterval(timer);
  timer = setInterval(() => {
    // Redrawing would throw away what somebody is typing or choosing.
    const busy = document.hidden || dialog.open || document.querySelector("main :is(input, select, button):focus");
    if (pages[page].live && !busy && !drawing) draw();
    else header();
  }, pages[page].every || 3000);
}

async function header(known) {
  if (!me) return;
  try {
    const s = known || await api("GET", "/status");
    document.getElementById("state")?.replaceChildren(
      h("span", { class: "state " + s.state }, s.state + (s.loading ? ", loading a map" : "")),
      s.simulated ? h("span", { class: "tag warn" }, "simulated game") : "");
    return s;
  } catch { /* the next round tries again */ }
}

let drawing = false; // so that a slow server isn't asked again before it answers
async function draw() {
  if (!me) return;
  const mine = ++generation;
  drawing = true;
  const main = document.querySelector("main");
  try {
    const content = await pages[page].view();
    if (mine === generation && main.isConnected) main.replaceChildren(...[content].flat().filter(Boolean));
  } catch (e) {
    if (mine === generation && me) toast(e.message, true);
  }
  if (mine === generation) drawing = false;
  if (page !== "overview" && page !== "livemap") header(); // those two do it themselves
}

addEventListener("hashchange", () => { if (me) layout(); });

// ---- pages ----

async function overview() {
  const [s, board] = await Promise.all([api("GET", "/status"), can("leaderboard.view") ? api("GET", "/leaderboard") : null]);
  header(s);
  const up = ["running", "starting"].includes(s.state);
  const facts = [["Server name", s.name], ["Players", `${s.players} of ${s.player_limit}`]];
  if (s.current_map) facts.push(["Current map", s.current_name], ["Reinforcements", s.tickets.join(" : ")]);
  if (s.current_map && s.scores.some(Boolean)) facts.push(["Score", s.scores.join(" : ")]);
  if (s.next_map) facts.push(["Next map", s.next_name]);
  return [
    section("Server", [
      can("match.end") && s.state === "running" && btn("End match", () =>
        confirmThen("End the match?", `Everybody moves on to ${s.next_name || "the next map"}.`, "End match", () => act("POST", "/match/end", undefined, "Match ended"))),
      can("server.control") && !up && s.state !== "stopping" && btn("Start", () => act("POST", "/server/start", undefined, "Starting"), "main"),
      can("server.control") && up && btn("Restart", () => confirmThen("Restart the server?", "All players are disconnected.", "Restart", () => act("POST", "/server/restart", undefined, "Restarting"))),
      can("server.control") && up && btn("Stop", () => confirmThen("Stop the server?", "All players are disconnected.", "Stop", () => act("POST", "/server/stop", undefined, "Stopped")), "danger"),
    ],
      s.detail && h("p", { class: "note" }, s.detail),
      h("dl", { class: "facts" }, facts.map(([k, v]) => h("div", {}, h("dt", {}, k), h("dd", {}, v))))),
    board && section("Leaderboard", [], table(["Player", "Team", "#Score", "#Kills", "#Deaths", "#K/D"],
      board.map((p) => [p.name, p.team, p.score, p.kills, p.deaths, kd(p.kd)]), "Nobody is playing.")),
    can("server.message") && s.state === "running" && section("Message to all players", [],
      h("form", { class: "row", onsubmit: (e) => { e.preventDefault(); document.activeElement.blur(); act("POST", "/message", { text: e.target.text.value }, "Message sent"); } },
        h("input", { name: "text", required: true, maxLength: 500, "aria-label": "Message", size: 40 }), h("button", {}, "Send"))),
  ];
}

// The live map keeps its bounds, so that it doesn't jump as units move about.
let bounds = null;
let markers = localStorage.getItem("markers") !== "off";
// Colors belong to the faction, so that it looks the same on every map. The
// second value stands for the default in the color dialog, which needs a number.
const factions = {
  Rebels: ["var(--side2)", "#c03a2b"], Empire: ["var(--side1)", "#1668b8"],
  Republic: ["var(--side1)", "#1668b8"], CIS: ["var(--side2)", "#c03a2b"], Neutral: ["var(--muted)", "#5a6a73"],
};

async function colorDialog() {
  let now;
  try { now = await api("GET", "/livemap/colors"); } catch (e) { return toast(e.message, true); }
  const shown = (f) => now[f.toLowerCase()] || factions[f][1];
  const save = (colors) => act("PUT", "/livemap/colors", colors, "Colors saved");
  const names = Object.keys(factions);
  openDialog("Team colors", "Everybody sees these on the live map.",
    [...names.map((f) => field(f, h("input", { type: "color", name: f, value: shown(f) }))),
      btn("Use the defaults", () => { dialog.close(); save(Object.fromEntries(names.map((f) => [f.toLowerCase(), ""]))); })],
    "Save", (v) => save(Object.fromEntries(names.filter((f) => v[f] !== shown(f)).map((f) => [f.toLowerCase(), v[f]]))));
}

function svg(tag, props, ...children) {
  const el = document.createElementNS("http://www.w3.org/2000/svg", tag);
  for (const [k, v] of Object.entries(props)) el.setAttribute(k, v);
  el.append(...children);
  return el;
}

async function liveMapPage() {
  const units = can("maps.positions") && markers;
  const s = await api("GET", "/status");
  header(s);
  const toggle = can("maps.positions") && h("label", { class: "check" }, h("input", { type: "checkbox", checked: markers,
    onchange: (e) => { markers = e.target.checked; localStorage.setItem("markers", markers ? "on" : "off"); e.target.blur(); draw(); } }), "Show players and bots");
  const tools = [toggle, can("maps.colors") && btn("Team colors", colorDialog)];
  const instead = (text) => section("Live map", tools, h("p", { class: "muted" }, text));
  if (s.state !== "running") return instead("The game server is not running.");
  let m;
  try { m = await api("GET", "/livemap" + (units ? "?units" : "")); } catch (e) { return instead(e.message); }
  if (!bounds || bounds.map !== m.map) bounds = { map: m.map, x0: Infinity, x1: -Infinity, z0: Infinity, z1: -Infinity };
  const b = bounds;
  for (const p of [...m.posts, ...m.units]) {
    b.x0 = Math.min(b.x0, p.x); b.x1 = Math.max(b.x1, p.x);
    b.z0 = Math.min(b.z0, p.z); b.z1 = Math.max(b.z1, p.z);
  }
  const side = (t) => t === 0 ? "Neutral" : m.teams[t] || `Team ${t}`;
  const sideColor = (t) => m.colors[side(t).toLowerCase()] || factions[side(t)]?.[0] || ["", "var(--side1)", "var(--side2)"][t] || "var(--natives)";
  const held = [1, 2, 0].map((t) => [t, m.posts.filter((p) => p.team === t).length]).filter(([t, n]) => t || n);
  const legend = h("div", { class: "row legend" }, held.map(([t, n]) =>
    h("span", {}, h("i", { style: `background:${sideColor(t)}` }), side(t) + (m.posts.length ? `: ${n} ${n === 1 ? "post" : "posts"}` : ""))),
    units && h("span", { class: "muted" }, "Players are ringed dots, bots plain dots, vehicles squares."));
  if (b.x0 > b.x1) return section("Live map: " + m.name, tools, h("p", { class: "muted" }, units ? "Nobody is on the map yet." : "This map has no command posts."));
  // Everything is drawn on a square 1000 units wide, whatever the map's size.
  let size = Math.max(b.x1 - b.x0, b.z1 - b.z0, 50) * 1.15, midX = (b.x0 + b.x1) / 2, midZ = (b.z0 + b.z1) / 2;
  if (m.picture?.half) [size, midX, midZ] = [2 * m.picture.half, m.picture.x, m.picture.z];
  else if (m.picture && m.posts.length) { // the game's own rule for such maps
    const [x0, x1, z0, z1] = [Math.min(...m.posts.map((p) => p.x)), Math.max(...m.posts.map((p) => p.x)), Math.min(...m.posts.map((p) => p.z)), Math.max(...m.posts.map((p) => p.z))];
    [size, midX, midZ] = [Math.max(x1 - x0, z1 - z0) + 200, (x0 + x1) / 2, (z0 + z1) / 2];
  }
  const px = (x) => ((x - midX) / size + .5) * 1000;
  const py = (z) => ((z - midZ) / size + .5) * 1000;
  const picture = svg("svg", { viewBox: "0 0 1000 1000", class: "livemap", role: "img", "aria-label": `Map of ${m.name}. ` + m.posts.map((p) => `${p.name}: ${side(p.team)}`).join(", ") });
  // The same element is used every second, so that the picture doesn't flicker.
  if (m.picture) picture.append(b.image ||= svg("image", { href: "/api/livemap/picture?map=" + encodeURIComponent(m.map), width: 1000, height: 1000, preserveAspectRatio: "none" }));
  for (const p of m.posts) {
    picture.append(svg("g", { transform: `translate(${px(p.x)} ${py(p.z)})` },
      svg("title", {}, `${p.name}: ${side(p.team)}`),
      svg("circle", { r: 26, fill: sideColor(p.team), "fill-opacity": .25, stroke: sideColor(p.team), "stroke-width": 5 }),
      svg("text", { "text-anchor": "middle", dy: 8 }, p.name.replace(/^cp/, ""))));
  }
  for (const u of [...m.units].sort((a, c) => a.human - c.human)) {
    const c = sideColor(u.team), g = svg("g", { transform: `translate(${px(u.x)} ${py(u.z)})` },
      svg("title", {}, `${u.human ? "Player" : "Bot"}, ${side(u.team)}${u.vehicle ? ", in a vehicle" : ""}`));
    if (u.human) g.append(svg("circle", { r: 15, fill: "var(--bg)", stroke: "var(--text)", "stroke-width": 4 }));
    g.append(u.vehicle ? svg("rect", { x: -9, y: -9, width: 18, height: 18, fill: c, stroke: "var(--bg)", "stroke-width": 2 }) : svg("circle", { r: 8, fill: c, stroke: "var(--bg)", "stroke-width": 2 }));
    picture.append(g);
  }
  return section("Live map: " + m.name, tools, legend, picture);
}

let filter = "";
async function mapsPage() {
  const [rot, inst, presets] = await Promise.all([api("GET", "/rotation"), api("GET", "/maps"), can("maps.presets") ? api("GET", "/presets") : null]);
  let pos = 0;
  const active = rot.entries.filter((e) => !e.removing).length;
  const rows = rot.entries.map((e) => {
    const i = e.removing ? -1 : pos++;
    return [
      i < 0 ? "" : i + 1, e.name, h("code", {}, e.map),
      h("span", { class: "row" }, e.playing && h("span", { class: "tag" }, "playing"), e.next && h("span", { class: "tag" }, "next"),
        e.removing && h("span", { class: "tag warn" }, "leaves after this match")),
      e.removing ? "" : h("span", {},
        can("maps.next") && !e.next && small("Play next", () => act("PUT", "/rotation/next", { id: e.id }, `${e.name} is next`)), " ",
        can("maps.order") && [
          h("button", { class: "small", type: "button", disabled: i === 0, "aria-label": `Move ${e.name} up`, onclick: () => act("POST", `/rotation/${e.id}/move`, { index: i - 1 }, "Moved") }, "↑"), " ",
          h("button", { class: "small", type: "button", disabled: i === active - 1, "aria-label": `Move ${e.name} down`, onclick: () => act("POST", `/rotation/${e.id}/move`, { index: i + 1 }, "Moved") }, "↓"), " "],
        can("maps.delete") && small("Delete", () => act("DELETE", `/rotation/${e.id}`, undefined, e.playing ? "It leaves after this match" : "Deleted"), "danger")),
    ];
  });
  const list = h("div", {});
  const showList = () => {
    const words = filter.toLowerCase().split(/\s+/);
    const hits = inst.maps.filter((m) => words.every((w) => `${m.name} ${m.era} ${m.mode} ${m.code} ${m.addon || ""}`.toLowerCase().includes(w)));
    list.replaceChildren(table(["Map", "Era", "Mode", "Code", ""], hits.map((m) => [
      m.name, m.era, m.mode, h("code", {}, m.code),
      h("span", {},
        can("maps.next") && small("Play next, once", () => act("PUT", "/rotation/next", { map: m.code }, `${m.name} is next`)), " ",
        can("maps.add") && small("Add", () => act("POST", "/rotation", { map: m.code }, `${m.name} added`))),
    ]), "No map matches."));
  };
  showList();
  return [
    section("Rotation", [
      h("label", { class: "check" }, h("input", { type: "checkbox", checked: rot.loop, disabled: !can("maps.loop"),
        onchange: (e) => { e.target.blur(); act("PUT", "/rotation/loop", { loop: e.target.checked }, e.target.checked ? "Loop on" : "Loop off"); } }), "Loop"),
      can("maps.next") && rot.chosen && btn("Back to normal order", () => act("DELETE", "/rotation/next", undefined, "Normal order")),
    ],
      rot.next_map && !rot.entries.some((e) => e.next) && h("p", {}, "Next, once: ", h("strong", {}, rot.next_name)),
      table(["", "Map", "Code", "", ""], rows, "The rotation is empty."),
      h("p", { class: "muted" }, rot.loop ? "After the last map, the list starts over." : "Loop is off: when the list ends, the last map repeats.")),
    presets && section("Presets", [btn("Save rotation as preset", () => openDialog("Save the rotation", "", [field("Name", h("input", { name: "name", required: true, maxLength: 64 }))], "Save",
      (v) => act("PUT", "/presets/" + encodeURIComponent(v.name), undefined, "Saved")))],
      table(["Name", "#Maps", "Loop", ""], presets.map((p) => [p.name, p.maps.length, p.loop ? "on" : "off", h("span", {},
        small("Load", () => confirmThen(`Load ${p.name}?`, "It replaces the present rotation. The current match plays on.", "Load", () => act("POST", `/presets/${encodeURIComponent(p.name)}/load`, undefined, "Loaded"))), " ",
        small("Delete", () => confirmThen(`Delete ${p.name}?`, "", "Delete", () => act("DELETE", "/presets/" + encodeURIComponent(p.name), undefined, "Deleted")), "danger"))]), "No presets yet.")),
    section("Installed maps", [h("input", { type: "search", placeholder: "Filter", "aria-label": "Filter maps", value: filter, oninput: (e) => { filter = e.target.value; showList(); } })],
      !inst.scanned && h("p", { class: "note" }, "This is the built-in list. The game files have not been read, so some maps may be missing or not exist."), list),
  ];
}

const durations = [["600", "10 minutes"], ["3600", "1 hour"], ["86400", "1 day"], ["604800", "1 week"], ["2592000", "30 days"]];
const awards = [["gunslinger", "Gunslinger: better pistol"], ["frenzy", "Frenzy: better rifle"], ["demolition", "Demolition: better rocket launcher"],
  ["marksman", "Marksman: better sniper rifle"], ["regulator", "Regulator: better shotgun"], ["technician", "Technician: vehicles repair themselves"],
  ["endurance", "Endurance: energy returns faster"], ["guardian", "Guardian: takes half the damage"], ["warhero", "War Hero: deals more damage"]];
const awardField = (first) => field("Award", h("select", { name: "award" }, [...first, ...awards].map(([v, t]) => h("option", { value: v }, t))));
const reason = () => field("Reason (optional)", h("input", { name: "reason", maxLength: 200 }));

async function playersPage() {
  const [players, blocks] = await Promise.all([api("GET", "/players"), can("players.block") ? api("GET", "/blocks") : null]);
  const send = (p, action, ok) => (v) => act("POST", `/players/${p.slot}/${action}`, { name: p.name, reason: v.reason || "", seconds: Number(v.seconds || 0) }, ok);
  return [
    section("Players", [], table(["Slot", "Player", "Team", "#Score", "#Ping", "Client ID", ""], players.map((p) => [
      p.slot, p.nickname ? h("span", {}, p.name, " ", h("span", { class: "muted", title: "Nickname of their account" }, `(${p.nickname})`)) : p.name, p.team, p.score, p.ping,
      p.id_ok ? h("code", { title: p.hash }, p.hash.slice(0, 8) + "…") : h("span", { class: "tag warn", title: "Missing, or the same as another player's. This player can be kicked but not blocked." }, "not unique"),
      h("div", { class: "actions" },
        can("players.kick") && [small("Swap team", () => send(p, "swap", "Team swapped")({})), " ",
          small("Kick", () => openDialog(`Kick ${p.name}?`, "They can rejoin right away.", [reason()], "Kick", send(p, "kick", "Kicked"))), " "],
        can("players.grant") && [small("Give award", () => openDialog(`Give ${p.name} an award?`, "",
          [awardField([["weapon", "Award weapon of their class"], ["all", "All that work for their class"]]), field("How long", h("select", { name: "keep" }, h("option", { value: "" }, "For one life"), h("option", { value: "1" }, "Until the map ends")))],
          "Give", (v) => act("POST", `/players/${p.slot}/grant`, { name: p.name, item: "award", award: v.award, keep: !!v.keep }))), " ",
          small("Remove award", () => openDialog(`Remove an award from ${p.name}?`, "They can earn it again.", [awardField([["all", "All awards"]])], "Remove",
            (v) => act("POST", `/players/${p.slot}/remove-award`, { name: p.name, award: v.award }))), " ",
          small("Hero", () => openDialog(`Make ${p.name} a hero?`, "", [field("Hero", h("select", { name: "other" }, h("option", { value: "" }, "Their side's"), h("option", { value: "1" }, "The other side's")),
            "They have 30 seconds to accept their side's hero. They become the other side's without being asked, for one life.")], "Give",
            (v) => act("POST", `/players/${p.slot}/grant`, { name: p.name, item: "hero", other: !!v.other }))), " "],
        can("players.kill") && [small("Kill", () => openDialog(`Kill ${p.name}?`, "It counts as a death and costs them 1 point.", [reason()], "Kill", send(p, "kill", "Killed")), "danger"), " "],
        can("players.block") && p.id_ok && [
          small("Timeout", () => openDialog(`Time out ${p.name}?`, "They are removed and can't rejoin until it ends.",
            [field("For", h("select", { name: "seconds" }, durations.map(([v, t]) => h("option", { value: v }, t)))), reason()], "Time out", send(p, "block", "Timed out"))), " ",
          small("Block", () => openDialog(`Block ${p.name}?`, "They are removed and can't rejoin until unblocked, under any name.", [reason()], "Block", send(p, "block", "Blocked")), "danger")]),
    ]), "Nobody is playing.")),
    blocks && section("Blocks and timeouts", [btn("Block a client ID", () => openDialog("Block a client ID", "For players who are not connected.", [
      field("Client ID", h("input", { name: "hash", required: true, pattern: "[0-9a-fA-F]{32}", title: "32 hexadecimal digits" })),
      field("Name (optional)", h("input", { name: "name", maxLength: 32 })),
      field("For", h("select", { name: "seconds" }, [[0, "Until unblocked"], ...durations].map(([v, t]) => h("option", { value: v }, t)))), reason()], "Block",
      (v) => act("POST", "/blocks", { ...v, seconds: Number(v.seconds) }, "Blocked")))],
      table(["Player", "Until", "By", "Reason", "Client ID", ""], blocks.map((b) => [
        b.name || "unknown", b.until ? when(b.until) : "unblocked", b.by, b.reason, h("code", { title: b.hash }, b.hash.slice(0, 8) + "…"),
        small("Unblock", () => act("DELETE", "/blocks/" + b.hash, undefined, "Unblocked"))]), "Nobody is blocked.")),
  ];
}

async function statsPage() {
  const all = can("stats.others");
  const rows = await api("GET", "/stats" + (all ? "?account=*" : ""));
  return section(all ? "Stored stats" : "My stats", all && [
    h("a", { href: "/api/stats/export?format=csv" }, "Export CSV"), h("a", { href: "/api/stats/export?format=json" }, "Export JSON")],
    table(["Account", "#Matches", "#Wins", "#Score", "#Kills", "#Deaths", "#K/D"],
      rows.map((s) => [s.account, s.matches, s.wins, s.score, s.kills, s.deaths, kd(s.kd)]), "No accounts."),
    h("p", { class: "muted" }, "Totals cover the matches of each account's linked game clients on this server."));
}

async function settingsPage() {
  const s = await api("GET", "/settings");
  const num = (label, name, min, max) => field(label, h("input", { name, type: "number", min, max, value: s[name], required: true }));
  const txt = (label, name, max) => field(label, h("input", { name, maxLength: max, value: s[name] }));
  const box = (label, name) => check(label, h("input", { name, type: "checkbox", checked: s[name] }));
  return section("Server settings", [], h("p", { class: "muted" }, "Changes apply when the game server next starts. With \"keep playing\" off, the match in play is finished with bots, and the next map waits for the players needed."),
    form(h("div", { class: "grid" },
      txt("Server name", "name", 31), txt("Password (empty for none)", "password", 15),
      num("Player limit", "player_limit", 1, 64), num("Players needed to start (0: start with bots only)", "min_players", 0, 64),
      num("Bots (-1: each map's own number)", "bots", -1, 64),
      field("Difficulty", h("select", { name: "difficulty" }, ["Easy", "Medium", "Hard"].map((t, i) => h("option", { value: i + 1, selected: s.difficulty === i + 1 }, t)))),
      num("Tick rate", "tick_rate", 10, 100), txt("LAN address to advertise (empty: automatic)", "lan_ip", 15),
      field("Who can join", h("select", { name: "join_from" }, [["lan", "Local network only"], ["tailscale", "Local network and Tailscale"], ["anyone", "Anyone"]]
        .map(([v, t]) => h("option", { value: v, selected: s.join_from === v }, t))),
        "With \"Anyone\", only the password and blocks protect the server if its ports are open to the internet."),
      box("Heroes", "heroes"), box("Friendly fire", "friendly_fire"), box("Keep playing when everyone leaves", "keep_playing"), box("Assign teams automatically", "auto_assign"), box("Balance teams between maps (needs automatic teams)", "balance_teams"), box("Start the game with the app", "auto_start")),
    async (v, f) => {
      for (const k of ["player_limit", "min_players", "bots", "difficulty", "tick_rate"]) v[k] = Number(v[k]);
      for (const k of ["heroes", "friendly_fire", "keep_playing", "auto_assign", "balance_teams", "auto_start"]) v[k] = f[k].checked;
      try { await api("PUT", "/settings", v); toast("Saved. Restart the server to apply."); } catch (e) { toast(e.message, true); }
    }, "Save"));
}

async function accountsPage() {
  const [users, perms] = await Promise.all([api("GET", "/users"), api("GET", "/perms")]);
  const path = (u) => "/users/" + encodeURIComponent(u.name);
  const tierSelect = (v) => h("select", { name: "tier" }, ["standard", "admin"].map((t) => h("option", { value: t, selected: t === v }, t)));
  return [
    section("Accounts", [btn("Create account", () => openDialog("Create an account", "Accounts are for running the server. Players don't need one.", [
      field("Name", h("input", { name: "name", required: true, maxLength: 32, pattern: "[A-Za-z0-9_.\\-]+", autocomplete: "off" })),
      field("Password", h("input", { name: "password", type: "password", required: true, minLength: 8, autocomplete: "new-password" })),
      field("Tier", tierSelect("standard"))], "Create", (v) => act("POST", "/users", v, "Created")), "main")],
      table(["Name", "Nickname", "Tier", "Linked clients", ""], users.map((u) => [
        u.name, u.nickname, u.tier,
        h("span", { class: "row" }, u.links.map((l) => h("span", {}, h("code", { title: l }, l.slice(0, 8) + "…"), " ",
          small("Unlink", () => confirmThen("Remove this link?", `${u.name} no longer gets this client's stats.`, "Unlink", () => act("DELETE", `${path(u)}/links/${l}`, undefined, "Unlinked"))))),
          small("Link", () => openDialog(`Link a client to ${u.name}`, "The account's owner can also do this from My account.", [field("Client ID", h("input", { name: "hash", required: true, pattern: "[0-9a-fA-F]{32}", title: "32 hexadecimal digits" }))], "Link", (v) => act("PUT", `${path(u)}/links/${v.hash}`, undefined, "Linked")))),
        h("span", {},
          small("Change tier", () => openDialog(`Tier of ${u.name}`, "This resets the account's permissions to the tier's defaults.", [field("Tier", tierSelect(u.tier))], "Change", (v) => act("PUT", path(u) + "/tier", v, "Changed"))), " ",
          small("Nickname", () => openDialog(`Nickname of ${u.name}`, "It stands for them in admin commands. Leave it empty for none.", [field("Nickname", h("input", { name: "nickname", maxLength: 32, value: u.nickname, autocomplete: "off" }))], "Save", (v) => act("PUT", path(u) + "/nickname", v, "Saved"))), " ",
          small("Password", () => openDialog(`New password for ${u.name}`, "It logs the account out everywhere.", [field("Password", h("input", { name: "password", type: "password", required: true, minLength: 8, autocomplete: "new-password" }))], "Set", (v) => act("PUT", path(u) + "/password", v, "Set"))), " ",
          small("Delete", () => confirmThen(`Delete ${u.name}?`, "Its client links go too.", "Delete", () => act("DELETE", path(u), undefined, "Deleted")), "danger")),
      ]), "No accounts.")),
    section("Permissions", [], h("div", { class: "scroll" }, h("table", {},
      h("thead", {}, h("tr", {}, h("th", {}, "Permission"), users.map((u) => h("th", {}, u.name)))),
      h("tbody", {}, perms.map((p) => h("tr", {}, h("td", {}, p.label), users.map((u) => h("td", {},
        h("input", { type: "checkbox", checked: u.perms[p.key], "aria-label": `${p.label}: ${u.name}`,
          onchange: async (e) => {
            await act("PUT", `${path(u)}/perms/${p.key}`, { allowed: e.target.checked }, "Saved");
            if (u.name === me.name) { me = await api("GET", "/me"); layout(); }
          } }))))))))),
  ];
}

async function logsPage() {
  const [lines, audit] = await Promise.all([api("GET", "/logs?n=300"), api("GET", "/audit?n=100")]);
  const pre = h("pre", { tabIndex: 0 }, lines.join("\n"));
  requestAnimationFrame(() => { pre.scrollTop = pre.scrollHeight; });
  return [
    section("Server log", [], pre),
    section("Admin history", [], table(["Time", "Account", "Action", "Target", "Reason"], audit.map((a) => [when(a.at), a.account, a.action, a.target, a.reason]), "Nothing yet.")),
  ];
}

async function backupsPage() {
  const files = await api("GET", "/backups");
  return section("Backups", [btn("Back up now", () => act("POST", "/backups", undefined, "Backed up"), "main")],
    h("p", { class: "muted" }, "A backup holds accounts, permissions, blocks, stats, the rotation and all settings. One is made every day and the last 14 are kept."),
    table(["Made", "#Size", ""], files.map((f) => [when(f.time), Math.ceil(f.size / 1024) + " KB", h("span", {},
      h("a", { href: "/api/backups/" + f.file }, "Download"), " ",
      small("Restore", () => confirmThen("Restore this backup?", "It replaces all accounts, blocks, stats and settings, and logs everybody out. The present state is backed up first.", "Restore", async () => {
        if (await act("POST", `/backups/${f.file}/restore`, undefined, "Restored")) start();
      })))]), "No backups yet."));
}

async function mePage() {
  me = await api("GET", "/me");
  const out = h("p", {});
  return [
    section("Linked game clients", [btn("Get a link code", async () => {
      try {
        const r = await api("POST", "/me/link");
        out.replaceChildren("Join the server and type this in the game chat within 10 minutes: ", h("strong", {}, h("code", {}, r.say)));
      } catch (e) { toast(e.message, true); }
    })],
      h("p", { class: "muted" }, "Link your account to your game to keep your stats here."), out,
      table(["Client ID"], me.links.map((l) => [h("code", {}, l)]), "No client is linked yet.")),
    section("Nickname", [], form([field("Nickname", h("input", { name: "nickname", maxLength: 32, value: me.nickname, autocomplete: "off" }), "It stands for you in admin commands such as !award. Your game must be linked. Leave it empty for none.")],
      (v) => act("PUT", "/me/nickname", v, "Saved"), "Save")),
    section("Change password", [], form([
      field("Current password", h("input", { name: "old", type: "password", required: true, autocomplete: "current-password" })),
      field("New password", h("input", { name: "new", type: "password", required: true, minLength: 8, autocomplete: "new-password" })),
      field("New password again", h("input", { name: "again", type: "password", required: true, autocomplete: "new-password" }))],
    async (v, f) => {
      if (v.new !== v.again) return toast("The passwords differ.", true);
      try { await api("POST", "/me/password", { old: v.old, new: v.new }); f.reset(); toast("Changed. Other sessions are logged out."); } catch (e) { toast(e.message, true); }
    }, "Change password")),
  ];
}

start();
