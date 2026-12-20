"use strict";
const $ = id => document.getElementById(id);
const cutRun = "cut-mock-01";
const machineRun = "machine-mock-01";

let online = false, playing = false, pending = false;

const targetAddress = $("target-address");
const targetError = $("target-error");
let targetEditing = false, targetPending = false, targetEnabled = false;

function syncMCDTarget(data) {
  targetEnabled = !!data?.enabled;
  if (data?.enabled && !targetEditing && !targetPending) {
    targetAddress.value = data.target || data.remote || "";
  }
  $("target-apply").disabled = !online || !targetEnabled || targetPending;
  const status = $("target-status");
  status.textContent = !online ? "等待后端" : !targetEnabled ? "UDP 未启用" :
    data.connected ? "MCD 已连接" : "等待回传";
  status.classList.toggle("online", !!data?.connected);
  status.title = data?.enabled ? [
    data.local && "本地监听 " + data.local,
    data.last_peer && "发送端 " + data.last_peer,
    data.last_rx && "最近回传 " + new Date(data.last_rx).toLocaleTimeString(),
    data.rx_error
  ].filter(Boolean).join(" · ") : "";
}

targetAddress.addEventListener("input", () => {
  targetEditing = true;
  targetError.hidden = true;
});
$("target-connect").onsubmit = async event => {
  event.preventDefault();
  if (targetPending) return;
  const target = targetAddress.value.trim();
  if (!target) return;
  targetPending = true;
  targetAddress.disabled = true;
  $("target-apply").disabled = true;
  targetError.hidden = true;
  print("> POST /api/v1/mcd/target " + JSON.stringify({target}), "request");
  try {
    const response = await fetch("/api/v1/mcd/target", {
      method:"POST", headers:{"Content-Type":"application/json"}, body:JSON.stringify({target})
    });
    const data = await response.json();
    if (!response.ok) throw Error(data.error === "stop recording before changing target" ?
      "请先停止并保存当前录制" : data.error || "HTTP " + response.status);
    targetEditing = false;
    targetAddress.value = data.target;
    if (!latestMCD || latestMCD.data.target !== data.target) {
      acceptMCD(data, JSON.stringify({type:"mcd",data}));
    }
    print("< UDP 目标已更新 " + data.target + " · 等待 MCD 回传", "request");
  } catch (err) {
    targetError.textContent = err.message;
    targetError.hidden = false;
    print("MCD 目标：" + err.message, "error");
  } finally {
    targetPending = false;
    targetAddress.disabled = false;
    syncMCDTarget(latestMCD?.data);
  }
};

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

// Bound both pending work and retained text. Large JSON is opened on demand;
// formatting every telemetry sample would otherwise create thousands of spans.
const logLimit = 600;
const logCharLimit = 2 * 1024 * 1024;
const highlightLimit = 1600;
let pendingLogs = [], pendingChars = 0, logScheduled = false;
let logEntries = [], retainedChars = 0, openedDetails = null;

function print(line, kind = "", snapshot, summaryText) {
  const entry = {line, kind, snapshot, summaryText};
  pendingLogs.push(entry);
  pendingChars += line.length;
  while (pendingLogs.length > logLimit || (pendingChars > logCharLimit && pendingLogs.length > 1)) {
    pendingChars -= pendingLogs.shift().line.length;
  }
  if (!logScheduled) {
    logScheduled = true;
    requestAnimationFrame(flushLogs);
  }
}

function logRow(line, kind, expanded = false) {
  const row = document.createElement("div");
  row.className = kind + (expanded ? " raw-json" : "");
  const start = line.search(/[\[{]/);
  if (kind === "error" || start < 0 || line.length > (expanded ? 16000 : highlightLimit)) {
    row.textContent = line;
  } else {
    row.append(line.slice(0, start));
    highlight(row, line.slice(start));
  }
  return row;
}

function logEntry({line, kind, snapshot, summaryText}) {
  if (snapshot && line.length > 500) {
    const known = Object.keys(snapshot.signal_meta).length;
    const total = Object.keys(snapshot.signals).length;
    summaryText = "snapshot  " + (snapshot.run || "—") + "  " + snapshot.status + "  ·  " + known + "/" + total + " 有值";
  }
  if (!summaryText && line.length <= highlightLimit) return logRow(line, kind);
  const details = document.createElement("details");
  details.className = kind + " log-details";
  label(details, "summary", (summaryText || "JSON · " + line.length.toLocaleString() + " 字符") + " · 展开 JSON", "request");
  let raw = null;
  details.ontoggle = () => {
    if (details.open && details.isConnected) {
      if (openedDetails && openedDetails !== details) openedDetails.open = false;
      openedDetails = details;
      if (!raw) {
        raw = logRow(line, kind, true);
        details.append(raw);
      }
    } else {
      raw?.remove();
      raw = null;
      if (openedDetails === details) openedDetails = null;
    }
  };
  return details;
}

function flushLogs() {
  logScheduled = false;
  if (!pendingLogs.length) return;
  const log = $("log");
  const follow = log.scrollHeight - log.scrollTop - log.clientHeight < 32;
  const fragment = document.createDocumentFragment();
  for (const entry of pendingLogs) {
    const node = logEntry(entry);
    logEntries.push({node, chars:entry.line.length});
    retainedChars += entry.line.length;
    fragment.append(node);
  }
  pendingLogs = [];
  pendingChars = 0;
  while (logEntries.length > logLimit || (retainedChars > logCharLimit && logEntries.length > 1)) {
    const {node, chars} = logEntries.shift();
    retainedChars -= chars;
    if (openedDetails === node) openedDetails = null;
    node.remove();
  }
  log.append(fragment);
  if (follow) log.scrollTop = log.scrollHeight;
}

function clearLogs() {
  pendingLogs = [];
  pendingChars = 0;
  logEntries = [];
  retainedChars = 0;
  openedDetails = null;
  $("log").replaceChildren();
}

function controls() {
  $("run").disabled = pending || playing;
  $("start").disabled = pending || !online || playing;
  $("stop").disabled = pending || !online || !playing;
  $("connection").classList.toggle("online", online);
  $("connection").textContent = online ? "WS 已连接" : "WS 连接中断，正在重试";
  syncMCDTarget(latestMCD?.data);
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
  if (method === "POST") selectSignalSource("replay");
  pending = true;
  controls();
  await request("replay", method);
  pending = false;
  controls();
}
$("start").onclick = () => replay("POST");
$("stop").onclick = () => replay("DELETE");
$("clear").onclick = clearLogs;
for (const button of document.querySelectorAll("[data-path]")) {
  button.onclick = () => request(button.dataset.path);
}

function label(parent, tag, text, className) {
  const el = document.createElement(tag);
  el.className = className;
  el.textContent = text;
  parent.append(el);
  return el;
}

const readings = new Map();
function addReading(group, key, name, unit = "") {
  const item = label($(group), "div", "", "metric");
  item.title = key;
  label(item, "dt", name, "");
  const value = label(item, "dd", "—", "");
  if (unit) label(value, "small", unit, "");
  const number = value.firstChild;
  if (!readings.has(key)) readings.set(key, []);
  readings.get(key).push(raw => {
    // Keep zero distinct from missing telemetry. Boolean states use 0 and 1.
    number.nodeValue = raw == null ? "—" : unit === "%"
      ? String(Number((raw * 100).toFixed(3))) : String(Number(raw));
    value.classList.toggle("missing", raw == null);
  });
}

function setupReadings() {
  addReading("machine","cut.entry_active","入口红外");
  addReading("machine","cut.ir2_active","第二路红外");
  addReading("machine","cut.conveyor.pwm","切根输送 PWM","%");
  addReading("machine","cut.blade.pwm","刀盘 PWM","%");
  addReading("machine","leaf.conveyor.pwm","去黄叶输送 PWM","%");
  for (let i = 1; i <= 3; i++) {
    addReading("machine","pack.servo" + i + ".pulse_us","舵机 " + i + " 脉宽","μs");
  }
  addReading("machine","leaf.pusher.direction","推杆方向");
  addReading("machine","pack.lift.direction","升降方向");
  addReading("machine","pack.pump.on_pin","开泵输出");
  addReading("machine","pack.pump.off_pin","关泵输出");
  addReading("cut","cut.entry_active","入口红外");
  addReading("cut","cut.ir2_active","第二路红外");
  addReading("cut","cut.blade_enable_cmd","刀盘命令");
}

function showTime(time) {
  $("elapsed").textContent = time == null ? "等待数据" : "最近事件 " + (time / 1000).toFixed(3) + " s";
}

function syncReadings() {
  if ($("signal-source").value !== "replay") return;
  const active = live.run === $("run").value;
  for (const [key,updates] of readings) {
    for (const update of updates) update(active ? live.signals[key] : null);
  }
  const times = active ? Object.values(live.signal_meta).map(m => m.t_ms) : [];
  showTime(times.length ? Math.max(...times) : null);
}

function selectRun() {
  const id = $("run").value;
  if ($("signal-source").value === "replay") {
    $("sample").textContent = id;
    $("cut").hidden = id !== cutRun;
    $("machine").hidden = id !== machineRun;
  }
  $("history").dataset.path = "runs/" + id + "/events";
  $("history").textContent = "GET /" + $("history").dataset.path;
  renderRows();
}
$("run").onchange = () => { selectSignalSource("replay"); selectRun(); };

// Snapshots and events are the only sources of live readings.
let dictionary = [];
let live = {run:"",status:"idle",signals:{},signal_meta:{}};
const signalRows = new Map();
const availability = {firmware:"STM32",camera:"MaixCAM 本地"};
const statusLabels = {idle:"等待回放",playing:"回放中",stopped:"已停止",completed:"已完成"};
const cutSignals = ["cut.entry_active","cut.blade_enable_cmd","cut.ir2_active"];

function updateScope() {
  if ($("signal-source").value === "mcd-recorded") {
    const replay = latestMCDReplay?.data;
    $("scope").textContent = replay ? (statusLabels[replay.status] || replay.status) +
      " · " + (replay.position_ms / 1000).toFixed(1) + " / " + (replay.duration_ms / 1000).toFixed(1) + " s" : "等待录制回放";
    return;
  }
  if ($("signal-source").value === "mcd") {
    const mcd = latestMCD?.data;
    $("scope").textContent = !online ? "连接中断" : !mcd ? "等待 MCD" :
      (mcd.connected ? "已连接" : "等待回传") + " · RX " + mcd.rx_packets.toLocaleString() +
      " · " + Object.keys(mcd.feedback || {}).length + " 项";
    return;
  }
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
  row.reading.textContent = JSON.stringify(value);
  row.reading.className = "reading " + valueClass(value);
  row.animation?.cancel();
  if (flash && value !== null) {
    row.animation = row.tr.animate([
      {backgroundColor:"#215c49"}, {backgroundColor:"#215c49",offset:0.22},
      {backgroundColor:"transparent"}
    ], {duration:1050});
  }
}

function syncRows() {
  syncReadings();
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

// MCD publishes full images at a different cadence from individual replay events.
// Keep just the newest image while the browser is busy or the tab is hidden.
let latestMCD = null, mcdScheduled = false, lastMCDRender = -Infinity;
let lastMCDLog = -Infinity, lastMCDStatus = "";
const mcdRows = new Map();
let mcdDefinitions = new Map();
let mcdDefinitionList = [];
let latestMCDReplay = null;
let recordedDefinitions = new Map(), recordedDefinitionList = [], recordedDefinitionID = "";
let recordingList = [], activeRecording = null, recordingProgress = null;
let recordingPending = false, recordingPolling = false, recordedRenderPending = false;
let recordingOptionsKey = "", lastRecordedLog = -Infinity, lastRecordedStatus = "";

function isRecordedSource() {
  return $("signal-source").value === "mcd-recorded";
}

function currentMCDDefinitions() {
  return isRecordedSource() ? recordedDefinitions : mcdDefinitions;
}

let renderedMCDDefinitions = null;
const mcdMetrics = [
  ["udp_infeed_entry_distancesensor_1_triggered", "入口红外", "", 1],
  ["udp_infeed_entry_distancesensor_1_distance_mm", "入口距离", "mm", 1],
  ["udp_infeed_side_distancesensor_1_triggered", "侧向红外", "", 1],
  ["udp_infeed_side_distancesensor_1_distance_mm", "侧向距离", "mm", 1],
  ["udp_belt_transportsurface_parallel_speed_mm_s", "输送带速度", "mm/s", 1],
  ["udp_sprocket_motor_hingejoint_1_speed_deg_s", "送料电机转速", "rpm", 1/6],
  ["udp_blade_joint_speed_deg_s", "刀盘转速", "rpm", 1/6],
  ["udp_roller_drive_hingejoint_1_speed_deg_s", "主动滚筒转速", "rpm", 1/6],
  ["udp_roller_idle_hingejoint_1_speed_deg_s", "从动滚筒转速", "rpm", 1/6],
  ["udp_test_block_com_x_mm", "物料位置 X", "mm", 1],
  ["udp_test_block_com_y_mm", "物料位置 Y", "mm", 1],
  ["udp_test_block_com_z_mm", "物料位置 Z", "mm", 1]
];
const mcdMetricNodes = new Map();

function setupMCDReadings() {
  for (const [signal, name, unit] of mcdMetrics) {
    const metric = label($("mcd-readings"), "div", "", "metric");
    metric.title = signal;
    label(metric, "dt", name, "");
    const value = label(metric, "dd", "—", "missing");
    if (unit) label(value, "small", unit, "");
    mcdMetricNodes.set(signal, {metric, value, number:value.firstChild});
  }
}

function syncMCDReadings(data) {
  const definitions = currentMCDDefinitions();
  const hasSignal = signal => definitions.has(signal) || Object.hasOwn(data?.feedback || {}, signal);
  $("mcd-readings").hidden = !mcdMetrics.some(([signal]) => hasSignal(signal));
  const recorded = isRecordedSource();
  $("sample").textContent = recorded ? "NX MCD · 录制回放" : "NX MCD · 实时仿真";
  $("readings-note").textContent = "仿真反馈 · 转速由角速度换算 · — 未收到数据";
  $("elapsed").textContent = recorded ? (data ? (data.position_ms / 1000).toFixed(2) + " / " + (data.duration_ms / 1000).toFixed(2) + " s" : "等待回放") :
    (data?.last_rx ? "最近回传 " + new Date(data.last_rx).toLocaleTimeString() : "等待 MCD");
  for (const [signal, , , scale] of mcdMetrics) {
    const raw = data?.feedback?.[signal];
    const text = raw == null ? "—" : String(Number((Number(raw)*scale).toFixed(3)));
    const node = mcdMetricNodes.get(signal);
    node.metric.hidden = !hasSignal(signal);
    if (node.number.nodeValue !== text) {
      node.number.nodeValue = text;
      node.value.classList.toggle("missing", raw == null);
    }
  }
}

function valueClass(value) {
  return value === null ? "literal-null" : typeof value === "boolean" ?
    "literal-" + value : typeof value === "number" ? "number" : "";
}

function selectSignalSource(source) {
  $("signal-source").value = source;
  $("replay-table").hidden = source !== "replay";
  $("mcd-table").hidden = source === "replay";
  if (source !== "replay") {
    $("machine").hidden = true;
    $("cut").hidden = true;
    const data = source === "mcd-recorded" ? latestMCDReplay?.data : latestMCD?.data;
    if (data) renderMCDRows(data);
    syncMCDReadings(data);
  } else {
    $("mcd-readings").hidden = true;
    $("sample").textContent = $("run").value;
    $("machine").hidden = $("run").value !== machineRun;
    $("cut").hidden = $("run").value !== cutRun;
    $("readings-note").textContent = "mock 模拟回放 · 开关 0 关 1 开 · 方向 −1 反向 0 停止 1 正向 · — 未收到数据";
    syncRows();
  }
  updateScope();
}
$("signal-source").onchange = () => selectSignalSource($("signal-source").value);

function renderMCDRows(data) {
  const values = data.feedback || {};
  const names = Object.keys(values);
  const definitions = currentMCDDefinitions();
  if (renderedMCDDefinitions !== definitions ||
      names.length !== mcdRows.size || names.some(name => !mcdRows.has(name))) {
    const list = isRecordedSource() ? recordedDefinitionList : mcdDefinitionList;
    const ordered = list.filter(def => Object.hasOwn(values, def.signal));
    const known = new Set(ordered.map(def => def.signal));
    for (const name of names) {
      if (!known.has(name)) ordered.push({signal:name, label:name, category:"MCD"});
    }
    const fragment = document.createDocumentFragment();
    let previousCategory = "";
    mcdRows.clear();
    for (const def of ordered) {
      if (def.category !== previousCategory) {
        const group = label(fragment, "tr", "", "mcd-group");
        const groupCell = label(group, "th", def.category || "MCD", "");
        groupCell.colSpan = 3;
        previousCategory = def.category;
      }
      const tr = label(fragment, "tr", "", "");
      tr.title = [def.object, def.signal, def.wire_unit && "报文单位 " + def.wire_unit].filter(Boolean).join(" · ");
      const field = label(tr, "td", def.label || def.signal, "");
      if (def.label && def.label !== def.signal) label(field, "small", def.signal, "mcd-field");
      const cell = label(tr, "td", "", "");
      const reading = label(cell, "b", "", "reading");
      if (def.unit) label(cell, "small", def.unit, "mcd-unit");
      label(tr, "td", def.offset == null ? "—" : String(def.offset), "mcd-offset");
      mcdRows.set(def.signal, {tr, reading});
    }
    $("mcd-values").replaceChildren(fragment);
    renderedMCDDefinitions = definitions;
  }
  for (const name of names) {
    const row = mcdRows.get(name);
    const value = values[name] ?? null;
    const text = value == null ? "—" : typeof value === "number" ?
      String(Number(value.toFixed(3))) : value ? "true" : "false";
    const changed = row.text !== undefined && row.text !== text && value !== null;
    if (row.text !== text) {
      row.text = text;
      row.reading.textContent = text;
      row.reading.className = "reading " + valueClass(value);
    }
    if (row.value !== value) {
      row.value = value;
      row.reading.title = value == null ? "" : String(value);
    }
    if (row.changed !== changed) {
      row.changed = changed;
      row.tr.classList.toggle("changed", changed);
    }
  }
}

function mcdSummary(data) {
  const peer = data.rx_peer || data.last_peer || "等待对端";
  return "mcd  " + (data.connected ? "connected" : "waiting") + "  ·  " + peer +
    "  ·  RX " + data.rx_packets.toLocaleString() + "  ·  " + data.last_bytes +
    " B  ·  rejected " + data.rejected_packets.toLocaleString();
}

function acceptMCD(data, raw) {
  latestMCD = {data, raw};
  if (mcdScheduled) return;
  mcdScheduled = true;
  const delay = Math.max(0, 100 - (performance.now() - lastMCDRender));
  setTimeout(() => requestAnimationFrame(renderMCD), delay);
}

function renderMCD(now) {
  mcdScheduled = false;
  if (!latestMCD) return;
  lastMCDRender = now;
  const {data, raw} = latestMCD;
  syncMCDTarget(data);
  const source = $("signal-source");
  if (source.hidden) {
    source.hidden = false;
    if (!playing) selectSignalSource("mcd");
  }
  updateRecordingControls();
  if (source.value === "mcd") {
    renderMCDRows(data);
    syncMCDReadings(data);
    updateScope();
  }
  // A compact history sample each second, plus changes in link/error state.
  // The latest complete frame is also available from GET /mcd at any time.
  if (isRecordedSource()) return;
  const status = [data.connected, data.rx_peer, data.rx_error, data.tx_error].join("|");
  if (now - lastMCDLog >= 1000 || status !== lastMCDStatus) {
    lastMCDLog = now;
    lastMCDStatus = status;
    print(raw, "mcd", undefined, mcdSummary(data));
  }
}

function durationLabel(ms) {
  return (ms / 1000).toFixed(1) + " s";
}

function updateRecordingControls() {
  $("recording-controls").hidden = !latestMCD?.data?.enabled && !recordingList.length && !activeRecording;
  const record = $("mcd-record");
  record.textContent = activeRecording ? "■ 停止并保存" : "● 录制 MCD";
  record.classList.toggle("recording", !!activeRecording);
  record.disabled = recordingPending || !online || (!activeRecording && !latestMCD?.data?.enabled);
  const saved = recordingList.filter(item => item.status !== "recording" && item.frame_count > 0);
  const key = saved.map(item => item.id + ":" + item.frame_count).join("|");
  const selector = $("mcd-recording");
  if (key !== recordingOptionsKey) {
    const previous = selector.value;
    selector.replaceChildren();
    const placeholder = label(selector, "option", "选择录制记录", "");
    placeholder.value = "";
    for (const item of saved) {
      const option = label(selector, "option",
        new Date(item.started_at).toLocaleString() + " · " + durationLabel(item.duration_ms) +
        " · " + item.frame_count.toLocaleString() + " 帧" + (item.status === "completed" ? "" : " · " + item.status), "");
      option.value = item.id;
    }
    selector.value = saved.some(item => item.id === previous) ? previous : saved[0]?.id || "";
    recordingOptionsKey = key;
  }
  const replayActive = recordingProgress?.status === "playing";
  selector.disabled = recordingPending || replayActive;
  $("mcd-play-recording").disabled = recordingPending || !online || !selector.value || replayActive;
  $("mcd-stop-recording-replay").hidden = !replayActive && !isRecordedSource();
  $("mcd-stop-recording-replay").disabled = recordingPending;
  if (latestMCDReplay || recordingProgress) {
    $("mcd-recorded-option").hidden = false;
    $("signal-source").hidden = false;
  }
  const status = $("recording-status");
  status.textContent = activeRecording ?
    "● 录制中 · " + activeRecording.frame_count.toLocaleString() + " 帧 · " + durationLabel(activeRecording.duration_ms) :
    replayActive ? "回放中 · " + durationLabel(recordingProgress.position_ms) + " / " + durationLabel(recordingProgress.duration_ms) :
    saved.length ? saved.length + " 份录制" : "录制原始 UDP 数据";
}

async function requestRecording(path, method = "GET", body) {
  const options = {method};
  if (body) {
    options.headers = {"Content-Type":"application/json"};
    options.body = JSON.stringify(body);
  }
  if (method !== "GET") print("> " + method + " /api/v1/" + path + (body ? " " + options.body : ""), "request");
  const response = await fetch("/api/v1/" + path, options);
  const result = await response.json();
  if (!response.ok) throw Error(result.error || "HTTP " + response.status);
  return result;
}

async function loadRecordedDefinitions(id) {
  if (recordedDefinitionID === id) return;
  const defs = await items("mcd/recordings/" + encodeURIComponent(id) + "/signals");
  const order = {"数字输入对应（仿真）":0,"MCD 仿真反馈":1,"机构状态":2,"链节转动":3,"挡条位置":4,"链节位置":5};
  defs.sort((a,b) => (order[a.category] ?? 6) - (order[b.category] ?? 6) || a.offset - b.offset);
  recordedDefinitionID = id;
  recordedDefinitionList = defs;
  recordedDefinitions = new Map(defs.map(d => [d.signal,d]));
  if (isRecordedSource() && latestMCDReplay?.data.id === id) renderMCDRows(latestMCDReplay.data);
}

async function refreshRecordings(includeCurrent = false) {
  if (recordingPolling) return;
  recordingPolling = true;
  try {
    const list = await requestRecording("mcd/recordings" + (includeCurrent ? "?current=1" : ""));
    recordingList = list.items || [];
    activeRecording = list.active;
    // WebSocket is authoritative for an ongoing replay; restore a saved
    // final image or recover when this page connects mid-replay.
    if (list.current && (!latestMCDReplay || latestMCDReplay.data.replay_id < list.current.replay_id ||
        (latestMCDReplay.data.replay_id === list.current.replay_id &&
         (latestMCDReplay.data.frame < list.current.frame || latestMCDReplay.data.status !== list.current.status)))) {
      acceptRecordedFrame(list.current, JSON.stringify({type:"mcd_replay",data:list.current}));
    } else if (list.playback && (!recordingProgress ||
        recordingProgress.replay_id < list.playback.replay_id ||
        (recordingProgress.replay_id === list.playback.replay_id &&
          recordingProgress.frame <= list.playback.frame))) {
      recordingProgress = list.playback;
    }
    updateRecordingControls();
  } catch (err) {
    // The status request is retried on the next interval.
  } finally {
    recordingPolling = false;
  }
}

async function recordingAction(action) {
  if (recordingPending) return;
  recordingPending = true;
  updateRecordingControls();
  try {
    await action();
  } catch (err) {
    print("MCD 录制回放：" + err.message, "error");
  } finally {
    recordingPending = false;
    await refreshRecordings();
    updateRecordingControls();
  }
}

$("mcd-record").onclick = () => recordingAction(async () => {
  const result = activeRecording ?
    await requestRecording("mcd/recording","DELETE") :
    await requestRecording("mcd/recordings","POST");
  activeRecording = result.status === "recording" ? result : null;
  print(JSON.stringify(result), "mcd");
  await refreshRecordings();
  if (result.status !== "recording" && result.frame_count > 0) $("mcd-recording").value = result.id;
});
$("mcd-recording").onchange = updateRecordingControls;
$("mcd-play-recording").onclick = () => recordingAction(async () => {
  const id = $("mcd-recording").value;
  if (!id) return;
  await loadRecordedDefinitions(id);
  lastRecordedLog = -Infinity;
  lastRecordedStatus = "";
  const result = await requestRecording("mcd/replay","POST",{id});
  if (!latestMCDReplay || latestMCDReplay.data.replay_id !== result.replay_id) {
    latestMCDReplay = {data:result,raw:JSON.stringify({type:"mcd_replay",data:result})};
  }
  recordingProgress = latestMCDReplay.data;
  $("mcd-recorded-option").hidden = false;
  $("signal-source").hidden = false;
  selectSignalSource("mcd-recorded");
});
$("mcd-stop-recording-replay").onclick = () => recordingAction(async () => {
  if (recordingProgress?.status === "playing") await requestRecording("mcd/replay","DELETE");
  selectSignalSource("mcd");
});

function acceptRecordedFrame(data, raw) {
  latestMCDReplay = {data, raw};
  recordingProgress = data;
  updateRecordingControls();
  if (recordedDefinitionID !== data.id) {
    loadRecordedDefinitions(data.id).catch(err => print("读取录制字段表：" + err.message, "error"));
  }
  if (!isRecordedSource() || recordedRenderPending) return;
  recordedRenderPending = true;
  requestAnimationFrame(now => {
    recordedRenderPending = false;
    if (!isRecordedSource() || !latestMCDReplay) return;
    const {data,raw} = latestMCDReplay;
    renderMCDRows(data);
    syncMCDReadings(data);
    updateScope();
    if (now - lastRecordedLog >= 1000 || lastRecordedStatus !== data.status) {
      print(raw, "mcd", undefined, "mcd replay  " + data.status + "  ·  " + durationLabel(data.position_ms) +
        " / " + durationLabel(data.duration_ms) + "  ·  frame " + data.frame);
      lastRecordedLog = now;
      lastRecordedStatus = data.status;
    }
  });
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
    if (data.run === $("run").value) {
      for (const update of readings.get(signal) ?? []) update(value);
      if ($("signal-source").value === "replay") showTime(t_ms);
      applyValue(signal,value,live.signal_meta[signal],true);
    }
  }
}

async function items(path) {
  const response = await fetch("/api/v1/" + path);
  if (!response.ok) throw Error("HTTP " + response.status);
  return (await response.json()).items;
}

async function loadReference() {
  try {
    dictionary = await items("signals");
    renderRows();
    if (document.activeElement === $("search")) searchReference();
  } catch (err) {
    print("无法读取信号字典：" + err.message, "error");
  }
}

async function loadMCDReference() {
  try {
    const defs = await items("mcd/signals");
    const order = {"数字输入对应（仿真）":0,"MCD 仿真反馈":1,"机构状态":2,"链节转动":3,"挡条位置":4,"链节位置":5};
    defs.sort((a,b) => (order[a.category] ?? 6) - (order[b.category] ?? 6) || a.offset - b.offset);
    mcdDefinitionList = defs;
    mcdDefinitions = new Map(defs.map(def => [def.signal,def]));
    if (latestMCD && $("signal-source").value === "mcd") renderMCDRows(latestMCD.data);
    if (document.activeElement === $("search")) searchReference();
  } catch (err) {
    print("无法读取 MCD 字段表：" + err.message, "error");
  }
}

// Search locally. Selecting a write endpoint displays its contract without changing playback.
const search = $("search");
const results = $("results");
const reference = [
  ["GET","health","服务和存储健康检查"],
  ["GET","mcd","NX MCD UDP / 仿真回传、连接状态、收发报文"],
  ["POST","mcd/target","切换 MCD UDP 对端目标 · target"],
  ["GET","mcd/signals","MCD 字段表、信号、NX 对象、单位和字节偏移"],
  ["GET","mcd/recordings","MCD 录制记录及回放状态"],
  ["POST","mcd/recordings","开始录制实时 UDP 数据"],
  ["DELETE","mcd/recording","停止录制并保存"],
  ["POST","mcd/replay","回放录制记录 · id"],
  ["DELETE","mcd/replay","停止录制回放"],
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
    selectSignalSource(item.mcd ? (isRecordedSource() ? "mcd-recorded" : "mcd") : "replay");
    const row = (item.mcd ? mcdRows : signalRows).get(item.definition.signal);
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
    for (const d of isRecordedSource() ? recordedDefinitionList : mcdDefinitionList) {
      entries.push({name:d.signal,detail:[d.label,d.unit,d.object].filter(Boolean).join(" · "),definition:d,mcd:true});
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
  socket.onopen = () => { loadMCDReference(); refreshRecordings(true); };
  socket.onmessage = ({data}) => {
    const msg = JSON.parse(data);
    if (msg.type === "mcd") {
      acceptMCD(msg.data, data);
      return;
    }
    if (msg.type === "mcd_replay") {
      acceptRecordedFrame(msg.data, data);
      return;
    }
    print(data.trimEnd(), msg.type, msg.type === "snapshot" ? msg.data : null);
    acceptLive(msg);
  };
  socket.onclose = () => {
    online = false;
    latestMCD = null;
    lastMCDStatus = "";
    for (const row of mcdRows.values()) {
      row.reading.textContent = "—";
      row.reading.className = "literal-null";
      row.reading.title = "";
      row.tr.classList.remove("changed");
      row.text = "—";
      row.value = null;
      row.changed = false;
    }
    if ($("signal-source").value !== "replay") syncMCDReadings(null);
    updateRecordingControls();
    updateScope();
    controls();
    print("WebSocket 连接中断，重连后可查询历史事件。", "error");
    setTimeout(connect, 1500);
  };
}
setupReadings();
setupMCDReadings();
selectRun();
connect();
loadReference();
setInterval(() => refreshRecordings(), 1000);
