"use strict";

// The panel is read-only. It reads its one-time token from the URL the agent
// opened and sends it as a header on every API call.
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

// renderConfig draws the 「配置」page from the API payload: every field's current
// value, default, effective-tier badge and input hint, plus the secret set/unset
// fact reported by the daemon. The page never contains a plaintext secret.
function renderConfig(data) {
  const secrets = data.secrets || {};
  document.getElementById("config-note").textContent =
    secrets.available ? "" : ("口令状态：" + (secrets.reason || "未知"));

  const root = document.getElementById("config-sections");
  root.replaceChildren();
  for (const section of data.sections || []) {
    const heading = document.createElement("h2");
    heading.textContent = section.title + "（" + section.name + "）";
    root.append(heading);

    const table = document.createElement("table");
    const head = document.createElement("thead");
    const headRow = document.createElement("tr");
    for (const label of ["字段", "当前值", "默认值", "分级"]) {
      const th = document.createElement("th");
      th.textContent = label;
      headRow.append(th);
    }
    head.append(headRow);
    table.append(head);

    const tbody = document.createElement("tbody");
    for (const field of section.fields) {
      const tr = document.createElement("tr");
      tr.append(text(field.key), text(field.value), text(field.default));

      const tier = document.createElement("td");
      tier.append(badge(TIER_LABELS[field.tier] || field.tier, "tier-" + field.tier));
      if (field.secret) {
        tier.append(document.createTextNode(" "));
        tier.append(badge("只读(口令)", "badge-secret"));
        tier.append(document.createTextNode(" " + secretStatusText(secrets, field.key)));
      }
      tr.append(tier);
      if (field.hint) tr.title = field.hint;
      tbody.append(tr);
    }
    table.append(tbody);
    root.append(table);
  }
}

async function loadConfig() {
  renderConfig(await api("/api/config"));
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
    ok: res.ok && data.ok !== false,
    message: data.message || data.error || ("HTTP " + res.status),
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

async function runService(action, label) {
  const target = document.getElementById("service-result");
  try {
    const res = await fetch("/api/service", {
      method: "POST",
      headers: { "X-FTPUP-Token": TOKEN, "Content-Type": "application/json" },
      body: JSON.stringify({ action }),
    });
    const data = await res.json().catch(() => ({}));
    const ok = res.ok && data.ok !== false;
    target.textContent = label + "：" + (ok ? "成功" : "失败") + " - " +
      (data.message || data.error || ("HTTP " + res.status));
    if (ok) await loadService();
  } catch (err) {
    target.textContent = label + "：错误 - " + err.message;
  }
}

document.getElementById("service-start").addEventListener("click", () => runService("start", "启动服务"));
document.getElementById("service-stop").addEventListener("click", () => runService("stop", "停止服务"));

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
