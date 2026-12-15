"use strict";
const $ = id => document.getElementById(id);
const cutRun = "cut-mock-01";
const machineRun = "machine-mock-01";

let online = false, playing = false, pending = false;

// Tokenize the wire text directly so copying preserves escapes and large integers.
function highlight(row, line) {
  const tokens = /"(?:[^"\\]|\\.)*"(\s*:)?|-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?|true|false|null/g;
  let pos = 0;
  for (const match of line.matchAll(tokens)) {
    row.append(line.slice(pos, match.index));
    const text = match[0];
    const token = document.createElement("span");
    token.className = match[1] ? "key" : text[0] === '"' ? "string" :
      /^[-0-9]/.test(text) ? "number" : "literal-" + text;
    token.textContent = match[1] ? text.slice(0, -match[1].length) : text;
    row.append(token);
    if (match[1]) row.append(match[1]);
    pos = match.index + text.length;
  }
  row.append(line.slice(pos));
}

function print(line, kind = "", snapshot) {
  const log = $("log");
  const row = document.createElement("div");
  row.className = kind;
  const start = line.search(/[\[{]/);
  if (kind === "error" || start < 0) {
    row.textContent = line;
  } else {
    row.append(line.slice(0, start));
    highlight(row, line.slice(start));
  }
  if (snapshot && line.length > 500) {
    const details = document.createElement("details");
    const summary = label(details, "summary", "", "request");
    const known = Object.keys(snapshot.signal_meta).length;
    const total = Object.keys(snapshot.signals).length;
    summary.append("snapshot  " + (snapshot.run || "—") + "  " + snapshot.status + "  ·  " + known + "/" + total + " 有值 · 展开 JSON");
    details.append(row);
    log.append(details);
  } else {
    log.append(row);
  }
  if (log.childElementCount > 1200) log.firstChild.remove();
  log.scrollTop = log.scrollHeight;
}

function controls() {
  $("run").disabled = pending || playing;
  $("start").disabled = pending || !online || playing;
  $("stop").disabled = pending || !online || !playing;
  $("connection").classList.toggle("online", online);
  $("connection").textContent = online ? "已连接" : "连接中断，正在重试";
}

async function request(path, method = "GET") {
  const url = "/api/v1/" + path;
  const options = {method};
  if (method === "POST") {
    options.headers = {"Content-Type":"application/json"};
    options.body = JSON.stringify({run:$("run").value, speed:1});
  }
  print("> " + method + " " + url + (options.body ? " " + options.body : ""), "request");
  try {
    const res = await fetch(url, options);
    const text = await res.text();
    if (!res.ok || method === "GET") {
      print("< HTTP " + res.status + " " + url, res.ok ? "request" : "error");
      print(text.trimEnd());
    }
  } catch (err) {
    print(String(err), "error");
  }
}

async function replay(method) {
  pending = true;
  controls();
  await request("replay", method);
  pending = false;
  controls();
}
$("start").onclick = () => replay("POST");
$("stop").onclick = () => replay("DELETE");
$("clear").onclick = () => $("log").replaceChildren();
for (const button of document.querySelectorAll("[data-path]")) {
  button.onclick = () => request(button.dataset.path);
}

// Use recorded timestamps, never browser arrival times or inferred feedback.
function label(parent, tag, text, className) {
  const el = document.createElement(tag);
  el.className = className;
  el.textContent = text;
  parent.append(el);
  return el;
}

function bar(parent, name, value, max, caption = value) {
  const row = label(parent, "div", "", "bar-row");
  label(row, "span", name, "name");
  const track = label(row, "div", "", "track");
  label(track, "div", "", "bar").style.width = 100 * value / max + "%";
  label(row, "b", caption, "amount");
}

function charts(items) {
  const rows = items.filter(e => e.run === cutRun && e.device === "cut" && e.source === "mock");
  const [entry, on, ir2, off] = rows;
  if (rows.length !== 4 || entry.signal !== "cut.entry_active" || entry.value !== true ||
      on.signal !== "cut.blade_enable_cmd" || on.value !== true ||
      ir2.signal !== "cut.ir2_active" || ir2.value !== true ||
      off.signal !== "cut.blade_enable_cmd" || off.value !== false ||
      rows.some((e,i) => i && e.t_ms <= rows[i-1].t_ms)) {
    $("summary").textContent = "记录与四事件样例不匹配，无法计算时序。";
    return;
  }
  const delays = [on.t_ms-entry.t_ms, off.t_ms-ir2.t_ms, off.t_ms-on.t_ms];
  const total = off.t_ms-entry.t_ms;
  const axis = Math.ceil(Math.max(...delays) / 500) * 500;
  const names = ["入口触发 → 开命令", "二路触发 → 关命令", "开启命令持续"];
  const bars = $("bars");
  delays.forEach((ms, i) => bar(bars,names[i],ms,axis));
  const scale = label(bars, "div", "", "scale");
  for (const n of [0, axis/2, axis]) label(scale, "span", n, "tick");
  const delta = delays[0] - delays[1];
  $("difference").textContent = delta === 0 ? "两段触发延时相同。" :
    "入口到开命令比二路到关命令" + (delta > 0 ? "多 " : "少 ") + Math.abs(delta) + " ms。";

  const position = e => 100 * (e.t_ms-entry.t_ms) / total + "%";
  $("span").textContent = "跨度 " + total + " ms";
  $("interval").style.left = position(on);
  const labels = ["入口触发", "开启命令", "二路触发", "关闭命令"];
  rows.forEach((e, i) => {
    const marker = label($("timeline"), "div", "", i % 2 ? "marker command" : "marker sensor");
    marker.style.left = position(e);
    marker.dataset.seq = e.seq;
    const info = label(marker, "div", labels[i], "info");
    label(info, "b", e.t_ms + " ms", "timestamp");
  });
  const percent = (100 * delays[2] / total).toFixed(1);
  $("ratio").textContent = "开启命令区间占首尾事件跨度的 " + percent + "%。";
  $("summary").hidden = true;
  $("charts").hidden = false;
}

function selectRun() {
  const id = $("run").value;
  $("cut").hidden = id !== cutRun;
  $("machine").hidden = id !== machineRun;
  $("history").dataset.path = "runs/" + id + "/events";
  $("history").textContent = "GET /" + $("history").dataset.path;
  renderRows();
}
$("run").onchange = selectRun;

function machineCharts(defs, events) {
  const latest = new Map(events.map(e => [e.signal,e]));
  const devices = [["cut","切根"], ["leaf","去黄叶 / 视觉"], ["pack","包装"]];
  const counts = devices.map(([id]) => events.filter(e => e.device === id).length);
  let known = 0;
  for (const [index,[device,name]] of devices.entries()) {
    const group = defs.filter(d => d.device === device);
    const n = group.filter(d => latest.has(d.signal)).length;
    known += n;
    bar($("available"),name,n,group.length,n + "/" + group.length);
    bar($("counts"),name,counts[index],Math.max(...counts));
  }
  $("missing").textContent = known + " 条信号有值，" + (defs.length-known) + " 条未知。";
  $("total").textContent = events.length + " 条模拟事件，首尾相隔 " +
    (events.at(-1).t_ms - events[0].t_ms) + " ms。";
  $("coverage").hidden = false;
  $("machineStatus").hidden = true;
}

// Only WS snapshots and events supply values. History is reserved for the charts.
let dictionary = [];
let live = {run:"",status:"idle",signals:{},signal_meta:{}};
const signalRows = new Map();
const availability = {model:"模型估算",derived:"推算",unavailable:"不可用",firmware:"固件",camera:"视觉",transport:"通信"};
const statusLabels = {idle:"等待回放",playing:"回放中",stopped:"已停止",completed:"已完成"};
const cutSignals = ["cut.entry_active","cut.blade_enable_cmd","cut.ir2_active"];

function updateScope() {
  const status = live.run === $("run").value ? live.status : "idle";
  $("scope").textContent = online ? statusLabels[status] : "连接中断";
}

function applyValue(name, value, meta, flash) {
  const row = signalRows.get(name);
  if (!row) return;
  row.source.textContent = meta?.source ?? "—";
  row.time.textContent = meta?.t_ms ?? "—";
  if (row.value === value) return;
  row.value = value;
  row.tr.classList.toggle("unknown", value === null);
  row.reading.replaceChildren();
  highlight(row.reading, JSON.stringify(value));
  row.animation?.cancel();
  if (flash && value !== null) {
    row.animation = row.tr.animate([
      {backgroundColor:"#215c49"}, {backgroundColor:"#215c49",offset:0.22},
      {backgroundColor:"transparent"}
    ], {duration:1050});
  }
}

function syncRows() {
  const active = live.run === $("run").value;
  for (const name of signalRows.keys()) {
    applyValue(name, active ? live.signals[name] ?? null : null,
      active ? live.signal_meta[name] : null, false);
  }
  updateScope();
}

function renderRows() {
  const cut = $("run").value === cutRun;
  const defs = dictionary.filter(d => !cut || d.device === "cut");
  // Keep row positions stable while values change. Pin the three cut sample signals.
  if (cut) defs.sort((a,b) => Number(cutSignals.includes(b.signal)) - Number(cutSignals.includes(a.signal)));
  signalRows.clear();
  $("values").replaceChildren();
  for (const d of defs) {
    const tr = label($("values"), "tr", "", "unknown");
    tr.title = d.description;
    const name = label(tr,"td",d.signal,"");
    label(name,"small",d.label,"");
    const cell = label(tr,"td","","");
    const reading = label(cell,"b","","reading");
    label(cell,"small",d.unit,"");
    const origin = label(tr,"td","","");
    const source = label(origin,"b","","source");
    const time = label(origin,"small","","");
    const kind = label(tr,"td",d.kind,"");
    label(kind,"small",availability[d.availability] ?? d.availability,"");
    signalRows.set(d.signal,{tr,reading,source,time});
  }
  $("values").closest(".table-wrap").scrollTop = 0;
  syncRows();
}

function acceptLive({type,data}) {
  if (type === "snapshot") {
    live = data;
    online = true;
    playing = data.status === "playing";
    if (playing && data.run !== $("run").value && [machineRun,cutRun].includes(data.run)) {
      $("run").value = data.run;
      selectRun();
    } else {
      syncRows();
    }
    controls();
  } else if (type === "event" && data.run === live.run) {
    const {signal,value,source,device,seq,t_ms} = data;
    live.signals[signal] = value;
    live.signal_meta[signal] = {source,device,seq,t_ms};
    if (data.run === $("run").value) applyValue(signal,value,live.signal_meta[signal],true);
  }
}

async function items(path) {
  const response = await fetch("/api/v1/" + path);
  if (!response.ok) throw Error("HTTP " + response.status);
  return (await response.json()).items;
}

async function loadHistory() {
  try {
    dictionary = await items("signals");
    renderRows();
    if (document.activeElement === $("search")) searchReference();
  } catch (err) {
    print("无法读取信号字典：" + err.message, "error");
  }
  for (const id of [cutRun, machineRun]) {
    try {
      const events = await items("runs/" + id + "/events");
      if (id === cutRun) charts(events);
      else if (dictionary.length) machineCharts(dictionary, events);
      else $("machineStatus").textContent = "信号字典不可用";
    } catch (err) {
      $(id === cutRun ? "summary" : "machineStatus").textContent = "无法读取记录：" + err.message;
    }
  }
}

// Search locally. Selecting a write endpoint displays its contract without changing playback.
const search = $("search");
const results = $("results");
const reference = [
  ["GET","health","服务和存储健康检查"],
  ["GET","runs","实验列表、事件数、时长"],
  ["GET","state","当前快照 · status / signals / signal_meta"],
  ["GET","runs/{id}/events","所选实验原始事件 · seq / t_ms / signal / value"],
  ["GET","signals","信号字典、单位和来源"],
  ["GET","parameters","参数列表 · ?component=cut"],
  ["POST","replay","启动回放 · run / speed"],
  ["DELETE","replay","停止回放，保留当前快照"],
  ["WS","live","实时事件流 · snapshot / event"]
];
function openReference(item) {
  search.blur();
  if (item.definition) {
    const row = signalRows.get(item.definition.signal);
    if (row) {
      row.tr.scrollIntoView({block:"center"});
      row.tr.animate([{outline:"1px solid #92c6ff"},{outline:"1px solid transparent"}],1300);
    }
    print(JSON.stringify(item.definition));
  } else if (item.method === "GET") {
    request(item.path.replace("{id}", $("run").value));
  } else {
    print(item.name + "  " + item.detail,"request");
  }
}

function closeReference() {
  results.hidden = true;
  search.setAttribute("aria-expanded","false");
  search.removeAttribute("aria-activedescendant");
}

function selectResult(option) {
  results.querySelector('[aria-selected="true"]')?.setAttribute("aria-selected","false");
  option.setAttribute("aria-selected","true");
  search.setAttribute("aria-activedescendant",option.id);
  option.scrollIntoView({block:"nearest"});
}

function searchReference() {
  const words = search.value.trim().toLowerCase().split(/\s+/);
  const entries = reference.map(([method,path,detail]) => ({
    method,path,detail,name:method + " /api/v1/" + path
  }));
  if (words[0]) {
    for (const d of dictionary) {
      entries.push({name:d.signal,detail:d.label + " · " + d.unit,definition:d});
    }
  }
  results.replaceChildren();
  for (const item of entries) {
    const index = [item.name,item.detail,item.definition?.description,item.definition?.kind,
      item.path?.replace("{id}",$("run").value)].join(" ").toLowerCase();
    if (!words.every(word => index.includes(word))) continue;
    const option = label(results,"div","","result");
    option.id = "ref-" + results.childElementCount;
    option.setAttribute("role","option");
    label(option,"b",item.name,"");
    label(option,"span",item.detail,"");
    option.onmousedown = event => event.preventDefault();
    option.onclick = () => openReference(item);
  }
  results.hidden = false;
  search.setAttribute("aria-expanded","true");
  if (results.firstChild) selectResult(results.firstChild);
  else {
    search.removeAttribute("aria-activedescendant");
    label(results,"div","没有匹配的接口或信号","empty");
  }
}

search.oninput = search.onfocus = searchReference;
search.onblur = closeReference;
search.onkeydown = event => {
  if (event.isComposing) return;
  const current = results.querySelector('[aria-selected="true"]');
  if (event.key === "Escape") {
    search.value = "";
    search.blur();
  } else if (event.key === "Enter") current?.click();
  else if (current && ["ArrowUp","ArrowDown"].includes(event.key)) {
    event.preventDefault();
    selectResult((event.key === "ArrowUp" ? current.previousElementSibling : current.nextElementSibling) || current);
  }
};
document.addEventListener("keydown", event => {
  if (event.key === "/" && !event.metaKey && !event.ctrlKey && !event.altKey &&
      !event.target.matches("input,select,textarea,[contenteditable]")) {
    event.preventDefault();
    search.focus();
    search.select();
  }
});

function connect() {
  const url = new URL("/api/v1/live", location.href);
  url.protocol = location.protocol === "https:" ? "wss:" : "ws:";
  const socket = new WebSocket(url);
  socket.onmessage = ({data}) => {
    const msg = JSON.parse(data);
    print(data.trimEnd(), msg.type, msg.type === "snapshot" ? msg.data : null);
    if (msg.type === "snapshot" || msg.type === "event") {
      for (const marker of $("timeline").querySelectorAll(".marker")) {
        marker.classList.toggle("active", msg.data.run === cutRun && msg.data.source === "mock" &&
          msg.data.device === "cut" && marker.dataset.seq === String(msg.data.seq));
      }
    }
    acceptLive(msg);
  };
  socket.onclose = () => {
    online = false;
    updateScope();
    controls();
    print("WebSocket 连接中断，重连后可查询历史事件。", "error");
    setTimeout(connect, 1500);
  };
}
selectRun();
connect();
loadHistory();
