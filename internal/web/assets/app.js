"use strict";

// The panel talks to the local agent only. It reads its one-time token from the
// URL the agent opened and sends it as a header on every API call, including the
// config write.
const TOKEN = new URLSearchParams(location.search).get("token") || "";

async function api(path) {
  const res = await fetch(path, { headers: { "X-FTPUP-Token": TOKEN } });
  if (!res.ok) {
    const detail = await res.json().catch(() => ({}));
    throw new Error(detail.error || ("HTTP " + res.status));
  }
  return res.json();
}

function humanSize(bytes) {
  if (!bytes) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let value = bytes;
  let i = 0;
  while (value >= 1024 && i < units.length - 1) {
    value /= 1024;
    i++;
  }
  return (i === 0 ? value : value.toFixed(1)) + " " + units[i];
}

function durationText(ms) {
  if (!ms || ms <= 0) return "-";
  if (ms < 1000) return ms + " ms";
  return (ms / 1000).toFixed(1) + " s";
}

function text(value) {
  const td = document.createElement("td");
  td.textContent = value == null || value === "" ? "-" : String(value);
  return td;
}

const state = { offset: 0, limit: 50 };

async function loadHistory() {
  const form = document.getElementById("history-filters");
  const params = new URLSearchParams();
  const file = form.file.value.trim();
  if (file) params.set("file", file);
  if (form.status.value) params.set("status", form.status.value);
  if (form.days.value !== "0") params.set("days", form.days.value);
  params.set("limit", String(state.limit));
  params.set("offset", String(state.offset));

  const data = await api("/api/history?" + params.toString());
  const tbody = document.getElementById("history-rows");
  tbody.replaceChildren();
  for (const item of data.items) {
    const tr = document.createElement("tr");
    tr.append(
      text(new Date(item.finished_at).toLocaleString()),
      text(item.file_name),
      text(humanSize(item.size)),
      text(item.status),
      text(durationText(durationMs(item))),
      text(item.remote_path),
      text(item.error),
    );
    tbody.append(tr);
  }
  const page = Math.floor(data.offset / (data.limit || state.limit)) + 1;
  document.getElementById("history-page").textContent =
    "第 " + page + " 页 · 本页 " + data.count + " 条";
  document.getElementById("history-prev").disabled = data.offset === 0;
  document.getElementById("history-next").disabled = data.count < data.limit;
}

function durationMs(item) {
  const started = Date.parse(item.started_at);
  const finished = Date.parse(item.finished_at);
  if (!started || !finished || finished < started) return 0;
  return finished - started;
}

async function loadStats() {
  const days = document.getElementById("stats-filters").days.value;
  const data = await api("/api/stats?days=" + days);
  const totals = data.totals || {};
  document.getElementById("stats-totals").textContent =
    "合计: 文件 " + (totals.files || 0) + " · 传输量 " + humanSize(totals.bytes) +
    " · 成功 " + (totals.ok || 0) + " · 失败 " + (totals.failed || 0) +
    " · 跳过 " + (totals.skipped || 0) + " · 日均 " + humanSize(data.average_bytes);

  const tbody = document.getElementById("stats-rows");
  tbody.replaceChildren();
  for (const day of data.days || []) {
    const tr = document.createElement("tr");
    tr.append(
      text(day.date),
      text(day.files),
      text(humanSize(day.bytes)),
      text(day.ok),
      text(day.failed),
      text(day.skipped),
    );
    tbody.append(tr);
  }
}

async function loadNotifications() {
  const data = await api("/api/notifications?limit=50");
  const list = document.getElementById("notification-list");
  list.replaceChildren();
  for (const item of data.items) {
    const li = document.createElement("li");
    li.className = "severity-" + item.severity;
    const title = document.createElement("strong");
    title.textContent = item.title;
    const meta = document.createElement("span");
    meta.className = "meta";
    meta.textContent = new Date(item.created_at).toLocaleString() +
      " · " + item.severity + (item.displayed_at ? " · 已显示" : " · 待显示");
    const body = document.createElement("pre");
    body.textContent = item.body;
    li.append(title, meta, body);
    list.append(li);
  }
}

async function loadStatus() {
  const data = await api("/api/status");
  renderRuntime(data.daemon || {});
  renderControl(data.control || {});
  document.getElementById("status-body").textContent = JSON.stringify(data, null, 2);
}

// TIER_LABELS renders a field's effective tier as the badge text the spec
// defines. An unknown tier from a newer daemon falls back to its raw value.
const TIER_LABELS = {
  "hot": "普通",
  "daemon-restart": "需重启守护进程",
  "agent-restart": "需重启代理",
  "no-op": "未生效",
};

function badge(text, className) {
  const span = document.createElement("span");
  span.className = "badge " + className;
  span.textContent = text;
  return span;
}

// secretStatusText renders a secret field's status from the daemon's report. A
// missing daemon or variable is "未知" (unknown), never a guess from this
// process's own environment.
function secretStatusText(secrets, key) {
  if (!secrets.available) return "未知";
  const status = (secrets.fields || {})[key];
  if (status === "set") return "已设置";
  if (status === "unset") return "未设置";
  return "未知";
}

// configState holds the 「配置」page's editing session: the fingerprint the last
// GET returned, one editable record per field, and the server-side per-field
// errors from a validate-only round trip. A page reload or a save rebuilds it.
const configState = { fingerprint: "", inputs: new Map(), serverErrors: new Map(), dirty: false, timer: null };

function errorSpan() {
  const span = document.createElement("span");
  span.className = "field-error";
  return span;
}

// buildControl returns the editing record for one field: the control element
// chosen by the field's schema type, a read() that yields the string the API
// expects, and the inline error element. It never builds a control for a secret
// *value* — only the ordinary variable-name field, marked secret.
function buildControl(field, secrets) {
  const rec = { field, errorEl: errorSpan() };
  let el;
  switch (field.type) {
    case "bool": {
      el = document.createElement("input");
      el.type = "checkbox";
      el.checked = field.value === "true";
      rec.read = () => (el.checked ? "true" : "false");
      break;
    }
    case "enum": {
      el = document.createElement("select");
      for (const opt of field.options || []) {
        const o = document.createElement("option");
        o.value = opt;
        o.textContent = opt;
        el.append(o);
      }
      if (!(field.options || []).includes(field.value)) {
        const o = document.createElement("option");
        o.value = field.value;
        o.textContent = field.value;
        el.append(o);
      }
      el.value = field.value;
      rec.read = () => el.value;
      break;
    }
    case "int": {
      el = document.createElement("input");
      el.type = "number";
      el.value = field.value;
      rec.read = () => el.value;
      break;
    }
    default: { // string / duration / string-list
      el = document.createElement("input");
      el.type = "text";
      el.value = field.value;
      rec.read = () => el.value.trim();
      break;
    }
  }
  el.title = field.hint || "";
  if (field.secret) {
    const status = secretStatusText(secrets, field.key);
    el.title = (field.hint ? field.hint + "；" : "") + "口令值只读（" + status + "），此处改的是环境变量名";
  }
  el.addEventListener("input", onConfigInput);
  el.addEventListener("change", onConfigInput);
  rec.element = el;
  return rec;
}

// isDuration mirrors the Go duration grammar closely enough for an immediate
// hint; the server re-parses it authoritatively.
function isDuration(v) {
  if (v === "0") return true;
  return /^(?:\d+(?:\.\d+)?(?:ns|us|µs|ms|s|m|h))+$/.test(v);
}

// localError is the immediate, syntax-only check (type / enum). Required and
// range rules depend on other fields, so the server enforces them, but a value
// that cannot even be represented is caught here before a round trip.
function localError(rec) {
  const v = rec.read();
  switch (rec.field.type) {
    case "int":
      return /^[+-]?\d+$/.test(v) ? "" : "必须是整数";
    case "duration":
      return isDuration(v) ? "" : "必须是时长，如 5m / 30s / 1h";
    case "enum":
      return (rec.field.options || []).includes(v) ? "" : "必须是：" + (rec.field.options || []).join(" / ");
    default:
      return "";
  }
}

// refresh recomputes inline errors and whether the save button may be pressed.
// Hard errors block the save; soft warnings never reach this path.
function refresh() {
  let dirty = false;
  let hard = false;
  for (const [key, rec] of configState.inputs) {
    const err = localError(rec) || configState.serverErrors.get(key) || "";
    rec.errorEl.textContent = err;
    rec.element.classList.toggle("invalid", !!err);
    if (err) hard = true;
    if (rec.read() !== rec.field.value) dirty = true;
  }
  configState.dirty = dirty;
  setSaveEnabled(dirty && !hard);
}

function onConfigInput() {
  refresh();
  scheduleValidate();
}

// collectEdits returns only the fields whose value differs from the last read.
function collectEdits() {
  const edits = {};
  for (const [key, rec] of configState.inputs) {
    const v = rec.read();
    if (v !== rec.field.value) edits[key] = v;
  }
  return edits;
}

// scheduleValidate debounces the validate-only round trip so the operator gets
// the server's full rule set (required / range / cross-field) while typing
// without a request per keystroke.
function scheduleValidate() {
  if (configState.timer) clearTimeout(configState.timer);
  configState.timer = setTimeout(runValidate, 250);
}

async function runValidate() {
  configState.timer = null;
  const edits = collectEdits();
  if (Object.keys(edits).length === 0) {
    configState.serverErrors.clear();
    renderWarnings([]);
    refresh();
    return;
  }
  try {
    const res = await fetch("/api/config", {
      method: "POST",
      headers: { "X-FTPUP-Token": TOKEN, "Content-Type": "application/json" },
      body: JSON.stringify({ validate_only: true, edits }),
    });
    applyValidation(await res.json().catch(() => ({})));
  } catch (err) {
    // Validation feedback is advisory; a failure here never touches uploads.
    console.warn("配置校验:", err);
  }
}

// applyValidation maps the server's single reason back to the field it names,
// when it names one, and refreshes the warnings the edit would produce.
function applyValidation(data) {
  configState.serverErrors.clear();
  renderWarnings(data.warnings || []);
  if (data.ok === false && data.message) {
    const key = matchFieldKey(data.message);
    if (key) {
      configState.serverErrors.set(key, data.message);
    } else {
      setConfigResult("校验未通过：" + data.message, "error");
    }
  }
  refresh();
}

function matchFieldKey(message) {
  for (const key of configState.inputs.keys()) {
    if (message.startsWith(key)) return key;
  }
  return "";
}

function renderWarnings(warnings) {
  const root = document.getElementById("config-warnings");
  root.replaceChildren();
  for (const w of warnings) {
    const p = document.createElement("p");
    p.className = "config-warning";
    p.textContent = "⚠ " + (w.key ? w.key + "：" : "") + w.message;
    root.append(p);
  }
}

function setSaveEnabled(enabled) {
  document.getElementById("config-save").disabled = !enabled;
}

function setConfigResult(message, kind) {
  const el = document.getElementById("config-result");
  el.textContent = message;
  el.className = "control-result" + (kind ? " " + kind : "");
}

// renderConfig draws the editable 「配置」page from the API payload: an input
// per field, its default, its effective-tier badge and hint, plus the soft
// warnings. The page never contains a plaintext secret.
function renderConfig(data) {
  const secrets = data.secrets || {};
  document.getElementById("config-note").textContent =
    secrets.available ? "" : ("口令状态：" + (secrets.reason || "未知"));

  configState.fingerprint = data.fingerprint || "";
  configState.inputs = new Map();
  configState.serverErrors = new Map();
  if (configState.timer) {
    clearTimeout(configState.timer);
    configState.timer = null;
  }
  renderWarnings(data.warnings || []);

  const root = document.getElementById("config-sections");
  root.replaceChildren();
  hideBanner();
  for (const section of data.sections || []) {
    const wrap = document.createElement("div");
    wrap.className = "config-section";
    const heading = document.createElement("h2");
    heading.textContent = section.title + "（" + section.name + "）";
    wrap.append(heading);

    const table = document.createElement("table");
    const head = document.createElement("thead");
    const headRow = document.createElement("tr");
    for (const label of ["字段", "值", "默认值", "分级"]) {
      const th = document.createElement("th");
      th.textContent = label;
      headRow.append(th);
    }
    head.append(headRow);
    table.append(head);

    const tbody = document.createElement("tbody");
    for (const field of section.fields) {
      const rec = buildControl(field, secrets);
      const tr = document.createElement("tr");
      tr.dataset.tier = field.tier;
      tr.append(text(field.key));

      const valueCell = document.createElement("td");
      valueCell.append(rec.element, rec.errorEl);
      tr.append(valueCell, text(field.default));

      const tier = document.createElement("td");
      tier.append(badge(TIER_LABELS[field.tier] || field.tier, "tier-" + field.tier));
      if (field.secret) {
        tier.append(document.createTextNode(" "));
        tier.append(badge("只读(口令)", "badge-secret"));
        tier.append(document.createTextNode(" " + secretStatusText(secrets, field.key)));
      }
      tr.append(tier);
      tbody.append(tr);
      configState.inputs.set(field.key, rec);
    }
    table.append(tbody);
    wrap.append(table);
    root.append(wrap);
  }
  refresh();
  applyRestartFilter();
  setConfigResult(configState.dirty ? "改动未保存" : "尚无改动");
}

async function loadConfig() {
  renderConfig(await api("/api/config"));
}

// saveConfig POSTs the changed fields with the fingerprint the page last read.
// A 409 means the file changed under us: the operator must confirm, and only
// then is force set — the panel never silently overwrites.
async function saveConfig() {
  const edits = collectEdits();
  if (Object.keys(edits).length === 0) {
    setConfigResult("没有改动");
    return;
  }
  let force = false;
  for (;;) {
    let res;
    try {
      res = await fetch("/api/config", {
        method: "POST",
        headers: { "X-FTPUP-Token": TOKEN, "Content-Type": "application/json" },
        body: JSON.stringify({ edits, fingerprint: configState.fingerprint, force }),
      });
    } catch (err) {
      setConfigResult("保存错误：" + err.message, "error");
      return;
    }
    const data = await res.json().catch(() => ({}));
    if (res.status === 409 && !force) {
      if (!confirm((data.error || "配置文件已被外部修改") + "。确认覆盖？")) {
        setConfigResult("已取消保存：" + (data.error || "配置已被外部修改"));
        return;
      }
      force = true;
      continue;
    }
    if (!res.ok || data.ok === false) {
      setConfigResult("保存失败：" + (data.error || data.message || ("HTTP " + res.status)), "error");
      return;
    }
    const extra = data.warnings && data.warnings.length ? "（" + data.warnings.length + " 条警告）" : "";
    const editedKeys = Object.keys(edits);
    await loadConfig();
    await applyConfigAfterSave(editedKeys, extra);
    return;
  }
}

// applyConfigAfterSave tells the daemon to reread ftpup.toml and reports the
// outcome in the top banner. Saving and applying are decoupled: the file is
// already on disk, so a missing daemon or an unavailable control channel only
// means the change takes effect at the next start — the panel never rolls the
// file back. The agent-restart count (ui.*, notify.min_interval) is computed
// here from the schema tiers because the reload response only covers the
// daemon's own hot / restart-required fields.
async function applyConfigAfterSave(editedKeys, extra) {
  const agentKeys = editedKeys.filter((key) => fieldTier(key) === "agent-restart");
  const agentNote = agentKeys.length > 0
    ? "；代理字段（" + agentKeys.join("、") + "）需重启代理生效"
    : "";

  let result;
  try {
    result = await sendControl("reload");
  } catch (err) {
    hideBanner();
    setConfigResult("已保存" + extra + "，下次启动生效（控制通道不可用：" + err.message + "）" + agentNote, "ok");
    return;
  }
  if (!result.ok) {
    hideBanner();
    // 503 (control disabled) and 502 (channel unavailable) both mean there is
    // no daemon to apply it now; the save stands and applies at the next start.
    if (result.status === 503 || result.status === 502) {
      setConfigResult("已保存" + extra + "，下次启动生效（守护进程未运行或控制通道不可用）" + agentNote, "ok");
    } else {
      setConfigResult("已保存" + extra + "，但配置重载失败：" + result.message + agentNote, "error");
    }
    return;
  }
  setConfigResult("保存成功" + extra, "ok");
  const applied = result.data.applied || [];
  const restart = result.data.restart_required || [];
  showApplyBanner(applied.length, restart.length, agentKeys);
}

// fieldTier looks a field's effective tier up in the last rendered schema.
function fieldTier(key) {
  const rec = configState.inputs.get(key);
  return rec ? rec.field.tier : "";
}

// showApplyBanner draws the top banner the spec requires after a save: how many
// fields applied hot, how many need a daemon restart, how many need an agent
// restart. The daemon-restart count also gates the 「重启服务」button.
function showApplyBanner(appliedCount, restartCount, agentKeys) {
  document.getElementById("config-banner-summary").textContent =
    "已热生效 " + appliedCount + " 项 / 需重启守护进程 " + restartCount +
    " 项 / 需重启代理 " + agentKeys.length + " 项";

  const agentLine = document.getElementById("config-banner-agent");
  if (agentKeys.length > 0) {
    agentLine.textContent = "需重启代理生效：" + agentKeys.join("、");
    agentLine.classList.remove("hidden");
  } else {
    agentLine.textContent = "";
    agentLine.classList.add("hidden");
  }

  const restartRow = document.getElementById("config-restart");
  restartRow.classList.toggle("hidden", restartCount === 0);
  document.getElementById("config-banner").classList.remove("hidden");
  if (restartCount > 0) {
    refreshRestartButton().catch((err) => {
      document.getElementById("config-restart-note").textContent =
        "进程级控制不可用：" + err.message;
    });
  }
}

function hideBanner() {
  document.getElementById("config-banner").classList.add("hidden");
}

// refreshRestartButton greys the restart button out with the reason the
// process-level control reports when this process may not restart the service.
async function refreshRestartButton() {
  const button = document.getElementById("config-restart-service");
  const note = document.getElementById("config-restart-note");
  const data = await api("/api/service");
  button.disabled = !data.controllable;
  note.textContent = data.controllable ? "" : (data.reason || "进程级控制不可用");
}

// applyRestartFilter hides every field row that is not a restart-required item
// when 「只看需重启项」 is checked, and hides a whole section once none of its
// rows survive the filter.
function applyRestartFilter() {
  const only = document.getElementById("config-only-restart").checked;
  for (const wrap of document.querySelectorAll("#config-sections .config-section")) {
    let visible = 0;
    for (const tr of wrap.querySelectorAll("tbody tr")) {
      const restart = tr.dataset.tier === "daemon-restart" || tr.dataset.tier === "agent-restart";
      const hidden = only && !restart;
      tr.classList.toggle("hidden", hidden);
      if (!hidden) visible++;
    }
    wrap.classList.toggle("hidden", visible === 0);
  }
}

// renderControl greys the functional-control buttons out when the daemon's
// control channel is disabled and shows why. It reuses the /api/status payload
// already fetched by loadStatus, so the panel asks for it only once.
function renderControl(control) {
  for (const button of document.querySelectorAll("#control .controls button")) {
    button.disabled = !control.available;
  }
  document.getElementById("control-note").textContent =
    control.available ? "" : (control.reason || "控制通道不可用");
}

// renderRuntime draws the daemon's live runtime area. When the daemon is not
// running (or the control channel is unavailable) it shows that state instead
// of an error, and never blocks the rest of the panel.
function renderRuntime(daemon) {
  const summary = document.getElementById("runtime-status");
  const files = document.getElementById("runtime-files");
  files.replaceChildren();
  if (!daemon.running) {
    summary.textContent = "未运行" + (daemon.reason ? "（" + daemon.reason + "）" : "");
    return;
  }
  const live = daemon.live || {};
  summary.textContent =
    (live.paused ? "已暂停" : "运行中") +
    " · 在途 " + (live.in_flight || 0) +
    " · 队列 " + (live.queued || 0) +
    " · " + (live.connected ? "连接正常" : "连接中断") +
    " · 重连 " + (live.reconnects || 0) + " 次";
  for (const path of live.files || []) {
    const li = document.createElement("li");
    li.textContent = path;
    files.append(li);
  }
}

// Poll the runtime area so "is it working?" stays current. A failed poll only
// degrades this area; it never surfaces as a fatal error.
function pollRuntime() {
  loadStatus().catch((err) => {
    document.getElementById("runtime-status").textContent = "未运行（" + err.message + "）";
    document.getElementById("runtime-files").replaceChildren();
  });
}

// sendControl POSTs a functional-control command. The panel never sends one
// without the run's token; the server enforces the token and same origin.
async function sendControl(cmd) {
  const res = await fetch("/api/control", {
    method: "POST",
    headers: { "X-FTPUP-Token": TOKEN, "Content-Type": "application/json" },
    body: JSON.stringify({ cmd }),
  });
  const data = await res.json().catch(() => ({}));
  return {
    status: res.status,
    ok: res.ok && data.ok !== false,
    message: data.message || data.error || ("HTTP " + res.status),
    data: data.data || {},
  };
}

async function runControl(cmd, label) {
  const target = document.getElementById("control-result");
  try {
    const result = await sendControl(cmd);
    target.textContent = label + "：" + (result.ok ? "成功" : "失败") + " - " + result.message;
  } catch (err) {
    target.textContent = label + "：错误 - " + err.message;
  }
}

const CONTROL_BUTTONS = [
  ["control-pause", "pause", "暂停上传"],
  ["control-resume", "resume", "恢复上传"],
  ["control-retry", "retry-now", "立即重试"],
  ["control-flush", "flush-now", "立即上报批次"],
];
for (const [id, cmd, label] of CONTROL_BUTTONS) {
  document.getElementById(id).addEventListener("click", () => runControl(cmd, label));
}

// loadService reads the daemon service's process-level state and greys the
// start/stop buttons out with a reason when this process may not control it.
async function loadService() {
  const data = await api("/api/service");
  const labels = { running: "运行中", stopped: "已停止", unknown: "未知" };
  document.getElementById("service-state").textContent =
    "服务状态：" + (labels[data.state] || data.state);
  for (const id of ["service-start", "service-stop"]) {
    document.getElementById(id).disabled = !data.controllable;
  }
  document.getElementById("service-note").textContent =
    data.controllable ? "" : (data.reason || "进程级控制不可用");
}

// sendServiceAction performs one process-level action (start/stop). The panel
// never sends one without the run's token; the server enforces the token,
// same-origin and the controllability check.
async function sendServiceAction(action) {
  const res = await fetch("/api/service", {
    method: "POST",
    headers: { "X-FTPUP-Token": TOKEN, "Content-Type": "application/json" },
    body: JSON.stringify({ action }),
  });
  const data = await res.json().catch(() => ({}));
  return {
    ok: res.ok && data.ok !== false,
    message: data.message || data.error || ("HTTP " + res.status),
  };
}

async function runService(action, label) {
  const target = document.getElementById("service-result");
  try {
    const result = await sendServiceAction(action);
    target.textContent = label + "：" + (result.ok ? "成功" : "失败") + " - " + result.message;
    if (result.ok) await loadService();
  } catch (err) {
    target.textContent = label + "：错误 - " + err.message;
  }
}

// restartService restarts the daemon by reusing process-level control: a stop
// followed by a start. The panel adds no new action; it relies on the same
// controllability check the service endpoints already enforce.
async function restartService() {
  const button = document.getElementById("config-restart-service");
  const note = document.getElementById("config-restart-note");
  button.disabled = true;
  note.textContent = "重启中…";
  try {
    const stopped = await sendServiceAction("stop");
    if (!stopped.ok) {
      note.textContent = "重启失败（停止）：" + stopped.message;
      button.disabled = false;
      return;
    }
    const started = await sendServiceAction("start");
    if (!started.ok) {
      note.textContent = "重启失败（启动）：" + started.message;
      button.disabled = false;
      return;
    }
    note.textContent = "服务已重启，需重启守护进程的改动已生效";
    await loadService();
  } catch (err) {
    note.textContent = "重启错误：" + err.message;
    button.disabled = false;
  }
}

document.getElementById("service-start").addEventListener("click", () => runService("start", "启动服务"));
document.getElementById("service-stop").addEventListener("click", () => runService("stop", "停止服务"));
document.getElementById("config-restart-service").addEventListener("click", () => restartService());

// The config save/revert buttons live outside the fetch helpers above so a
// failure anywhere here can only log; it never touches uploads or batches.
document.getElementById("config-save").addEventListener("click", () => saveConfig());
document.getElementById("config-reload").addEventListener("click", () => loadConfig().catch(showError));
document.getElementById("config-only-restart").addEventListener("change", applyRestartFilter);

function activate(tab) {
  for (const section of document.querySelectorAll(".tab")) {
    section.classList.toggle("hidden", section.id !== tab);
  }
  for (const button of document.querySelectorAll("nav button")) {
    button.classList.toggle("active", button.dataset.tab === tab);
  }
}

document.querySelectorAll("nav button").forEach((button) => {
  button.addEventListener("click", () => activate(button.dataset.tab));
});
document.getElementById("history-filters").addEventListener("submit", (e) => {
  e.preventDefault();
  state.offset = 0;
  loadHistory().catch(showError);
});
document.getElementById("history-prev").addEventListener("click", () => {
  state.offset = Math.max(0, state.offset - state.limit);
  loadHistory().catch(showError);
});
document.getElementById("history-next").addEventListener("click", () => {
  state.offset += state.limit;
  loadHistory().catch(showError);
});
document.getElementById("stats-filters").addEventListener("submit", (e) => {
  e.preventDefault();
  loadStats().catch(showError);
});

function showError(err) {
  document.getElementById("status-body").textContent = "错误: " + err.message;
}

loadHistory().catch(showError);
loadStats().catch(showError);
loadNotifications().catch(showError);
loadConfig().catch(showError);
// pollRuntime fetches /api/status once and renders both the live runtime area
// and the functional-control availability, so there is no second status fetch.
pollRuntime();
loadService().catch(showError);

// Refresh the live runtime area roughly every two seconds.
setInterval(pollRuntime, 2000);
