"use strict";

const $ = (id) => document.getElementById(id);

const modeHints = {
  both: "Splits the site name across two TLS records and several TCP packets. Works against the most blocking systems.",
  tlsrec: "Splits the TLS handshake into two records. Fast, with no delay.",
  tcp: "Sends the handshake in several small TCP packets, with a short pause between them.",
  none: "fdpi passes traffic through unchanged. Useful to compare.",
};
const modeNames = { none: "Off", tlsrec: "Split TLS records", tcp: "Split TCP packets", both: "Both" };
const presetDNS = ["https://1.1.1.1/dns-query", "https://8.8.8.8/dns-query", "https://9.9.9.9/dns-query", ""];

let state = null;
let formDirty = false;
let stopped = false;

async function api(path, body) {
  const opts = { headers: { "X-Fdpi": "1" }, credentials: "same-origin" };
  if (body !== undefined) {
    opts.method = "POST";
    opts.headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(body);
  }
  const res = await fetch(path, opts);
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || res.statusText);
  return data;
}

function showStopped(title, detail) {
  stopped = true;
  $("stopped-title").textContent = title;
  $("stopped-detail").textContent = detail;
  $("stopped").hidden = false;
}

async function refresh() {
  if (stopped) return;
  try {
    state = await api("/api/state");
  } catch (e) {
    showStopped("fdpi isn't running", "Start it from the Start menu, then reopen this window.");
    return;
  }
  render();
}

function render() {
  const s = state;
  $("version").textContent = s.version;
  const card = $("status-card");
  card.classList.toggle("active", !s.paused);
  $("status-title").textContent = s.paused ? "Paused" : "Active";
  $("status-detail").textContent = s.paused
    ? "Windows is connecting directly. fdpi isn't changing anything."
    : "Browser traffic goes through fdpi, which splits site names so blocking can't read them.";
  const btn = $("pause-btn");
  btn.disabled = false;
  btn.textContent = s.paused ? "Resume" : "Pause";
  btn.className = s.paused ? "primary" : "";
  $("stats").textContent = `${s.total} connection${s.total === 1 ? "" : "s"} since fdpi started` +
    (s.failed ? `, ${s.failed} couldn't connect` : "");

  if (!formDirty) {
    $("mode").value = s.mode;
    $("delay").value = s.delayMs;
    if (presetDNS.includes(s.doh)) {
      $("dns").value = s.doh;
      $("dns-custom").hidden = true;
    } else {
      $("dns").value = "custom";
      $("dns-custom").hidden = false;
      $("dns-custom").value = s.doh;
    }
    $("mode-hint").textContent = modeHints[s.mode] || "";
  }
  $("autostart").checked = s.autostart;
  $("autostart").disabled = !s.installed;
  $("uninstall-btn").hidden = !s.installed;

  const list = $("recent");
  list.replaceChildren();
  if (!s.recent || s.recent.length === 0) {
    const li = document.createElement("li");
    li.className = "empty";
    li.textContent = "Nothing yet.";
    list.append(li);
  } else {
    for (const ev of s.recent) {
      const li = document.createElement("li");
      const host = document.createElement("span");
      host.className = "host";
      host.textContent = ev.host;
      const res = document.createElement("span");
      res.className = ev.err ? "bad" : "ok";
      res.textContent = ev.err ? "failed" : "ok";
      if (ev.err) res.title = ev.err;
      const when = document.createElement("span");
      when.className = "when";
      when.textContent = new Date(ev.time).toLocaleTimeString();
      li.append(host, res, when);
      list.append(li);
    }
  }
}

$("pause-btn").addEventListener("click", async () => {
  $("pause-btn").disabled = true;
  try {
    await api("/api/pause", { paused: !state.paused });
  } catch (e) {
    alert("Couldn't change: " + e.message);
  }
  refresh();
});

for (const id of ["mode", "delay", "dns", "dns-custom"]) {
  $(id).addEventListener("input", () => {
    formDirty = true;
    $("save-msg").textContent = "";
    $("mode-hint").textContent = modeHints[$("mode").value] || "";
    $("dns-custom").hidden = $("dns").value !== "custom";
  });
}

function currentDNS() {
  return $("dns").value === "custom" ? $("dns-custom").value.trim() : $("dns").value;
}

async function saveSettings(mode) {
  const body = {
    mode: mode || $("mode").value,
    delayMs: parseInt($("delay").value, 10) || 0,
    doh: currentDNS(),
  };
  await api("/api/settings", body);
  formDirty = false;
  $("save-msg").textContent = "Saved.";
  await refresh();
}

$("settings-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  $("save-msg").textContent = "Saving…";
  try {
    await saveSettings();
  } catch (e) {
    $("save-msg").textContent = "Not saved: " + e.message;
  }
});

$("autostart").addEventListener("change", async () => {
  try {
    await api("/api/autostart", { enabled: $("autostart").checked });
  } catch (e) {
    alert("Couldn't change: " + e.message);
  }
  refresh();
});

$("test-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const host = $("test-host").value.trim();
  if (!host) return;
  $("test-btn").disabled = true;
  $("test-btn").textContent = "Testing…";
  $("test-out").hidden = false;
  $("test-summary").textContent = `Trying ${host} with each method…`;
  $("test-rows").replaceChildren();
  try {
    const out = await api("/api/test", { host });
    showResults(out.host, out.results);
  } catch (e) {
    $("test-summary").textContent = e.message;
  } finally {
    $("test-btn").disabled = false;
    $("test-btn").textContent = "Test";
  }
});

function showResults(host, results) {
  const byMode = Object.fromEntries(results.map((r) => [r.mode, r]));
  const working = ["both", "tlsrec", "tcp"].filter((m) => byMode[m] && byMode[m].ok);
  let summary;
  if (byMode.none && byMode.none.ok) {
    summary = `${host} isn't blocked on your network: it works even without fdpi.`;
  } else if (working.length) {
    const best = working.includes(state.mode) ? state.mode : working[0];
    summary = best === state.mode
      ? `${host} is blocked, and fdpi gets through with your current method.`
      : `${host} is blocked. Your current method doesn't get through, but "${modeNames[best]}" does: click Use below.`;
  } else {
    summary = `fdpi couldn't get through to ${host} with any method. It may be blocked by IP address, which splitting can't get around.`;
  }
  $("test-summary").textContent = summary;

  const rows = $("test-rows");
  rows.replaceChildren();
  for (const r of results) {
    const tr = document.createElement("tr");
    const name = document.createElement("td");
    name.textContent = modeNames[r.mode] + (r.mode === "none" ? " (no fdpi)" : "");
    const res = document.createElement("td");
    res.className = r.ok ? "ok" : "bad";
    res.textContent = r.ok ? "Works" : r.err;
    const time = document.createElement("td");
    time.className = "muted";
    time.textContent = r.ok ? `${r.ms} ms` : "";
    const act = document.createElement("td");
    if (r.ok && r.mode !== "none" && r.mode !== state.mode) {
      const b = document.createElement("button");
      b.type = "button";
      b.className = "small";
      b.textContent = "Use";
      b.addEventListener("click", async () => {
        try {
          await saveSettings(r.mode);
          showResults(host, results);
        } catch (e) {
          alert("Couldn't change: " + e.message);
        }
      });
      act.append(b);
    } else if (r.mode === state.mode) {
      act.className = "muted";
      act.textContent = "current";
    }
    tr.append(name, res, time, act);
    rows.append(tr);
  }
}

$("clear-btn").addEventListener("click", async () => {
  await api("/api/recent/clear", {}).catch(() => {});
  refresh();
});

$("log-btn").addEventListener("click", () => api("/api/log/open", {}).catch((e) => alert(e.message)));

$("quit-btn").addEventListener("click", async () => {
  if (!confirm("Quit fdpi? Blocked sites won't open until it starts again. Windows goes back to a direct connection.")) return;
  await api("/api/quit", {}).catch(() => {});
  showStopped("fdpi has stopped", "Windows is connecting directly again. Start fdpi from the Start menu when you need it.");
});

$("uninstall-btn").addEventListener("click", async () => {
  if (!confirm("Uninstall fdpi? This removes it from this computer and switches the Windows proxy setting back off.")) return;
  try {
    await api("/api/uninstall", {});
    showStopped("Uninstalling fdpi…", "You can close this window.");
  } catch (e) {
    alert("Couldn't uninstall: " + e.message);
  }
});

refresh();
setInterval(refresh, 2000);
