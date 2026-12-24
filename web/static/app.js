"use strict";
const $ = (id) => document.getElementById(id);
const labels = {
  idle: "待機中",
  locked: "送信ロック中",
  queued: "準備待ち",
  preparing: "準備中",
  ready: "準備完了",
  playing: "送出中",
  backoff: "再試行待ち",
  stopping: "停止処理中",
  keepalive: "セッション保持中",
};
const clock = (sec) => {
  const s = Math.floor(Math.max(0, sec || 0));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
};
let state = null,
  connected = false,
  busy = false,
  queueKey = "",
  failureKey = "";
function controls() {
  const off = !state || !connected || busy,
    locked = state?.locked;
  $("skip").disabled = off || !state?.current;
  $("stop").disabled =
    off ||
    (!state?.current && !["keepalive", "stopping"].includes(state?.state));
  $("lock").disabled = off;
  $("clear").disabled = off || !state?.pending.length;
  $("addUrl").disabled = off || locked || state?.dry_run;
  $("addFile").disabled = off || locked || !$("file").value;
  for (const b of $("queue").querySelectorAll("button"))
    b.disabled = off || b.dataset.edge === "true";
}
function render(s) {
  state = s;
  const cur = s.current,
    duration = cur?.duration_s || 0,
    elapsed = Math.min(duration, s.elapsed_s);
  $("connection").textContent = connected ? "接続済み" : "再接続中";
  $("output").textContent = s.dry_run ? "DRY RUN" : "LIVE OUTPUT";
  $("output").classList.toggle("live", !s.dry_run);
  $("current").textContent = cur?.title || "素材を待っています";
  $("stage").textContent = labels[s.state] || s.state;
  $("mode").textContent = s.mode.toUpperCase();
  $("clock").textContent = clock(elapsed) + " / " + clock(duration);
  $("progress").max = duration || 1;
  $("progress").value = elapsed;
  $("offline").textContent = s.dry_run
    ? "ドライランでは URL を取得しません。"
    : "";
  $("lock").textContent = s.locked ? "ロックを解除" : "送信ロック";
  $("lock").setAttribute("aria-pressed", String(s.locked));
  $("count").textContent = String(s.pending.length).padStart(2, "0");
  $("empty").hidden = s.pending.length > 0;
  const key = JSON.stringify(s.pending);
  if (key !== queueKey) {
    queueKey = key;
    $("queue").replaceChildren(
      ...s.pending.map((item, i) => {
        const li = document.createElement("li"),
          title = document.createElement("div"),
          tools = document.createElement("div"),
          stage = document.createElement("span");
        title.className = "rowTitle";
        title.textContent = `${i + 1}. ${item.title}`;
        tools.className = "rowTools";
        stage.textContent = labels[item.stage] || item.stage;
        tools.append(stage);
        for (const [text, name, op, to, edge] of [
          ["↑", "前へ", "move", i, i === 0],
          ["↓", "後へ", "move", i + 2, i === s.pending.length - 1],
          ["削除", "削除", "rm", 0, false],
        ]) {
          const b = document.createElement("button");
          b.textContent = text;
          b.setAttribute("aria-label", `${item.title}：${name}`);
          b.dataset.edge = edge;
          b.onclick = () => command({ op, id: item.id, to });
          tools.append(b);
        }
        li.append(title, tools);
        return li;
      }),
    );
  }
  const failures = s.recent_failures || [],
    fk = JSON.stringify(failures);
  $("failCount").textContent = failures.length;
  if (fk !== failureKey) {
    failureKey = fk;
    $("failures").replaceChildren(
      ...failures.map((f) => {
        const li = document.createElement("li");
        li.textContent = `${new Date(f.time).toLocaleTimeString()} · ${f.title} — ${f.reason}`;
        return li;
      }),
    );
  }
  if (s.store_error)
    $("notice").textContent = "状態をディスクに保存できません。";
  controls();
}
async function command(c) {
  if (busy || !connected) return false;
  busy = true;
  controls();
  try {
    const r = await fetch("/api/v1/command", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(c),
    });
    if (!r.ok) throw Error((await r.text()).trim());
    $("notice").textContent = "";
    render(await r.json());
    return true;
  } catch (e) {
    $("notice").textContent = e.message;
    return false;
  } finally {
    busy = false;
    controls();
  }
}
async function library() {
  try {
    const r = await fetch("/api/v1/library");
    if (!r.ok) throw Error("ライブラリを取得できません");
    const names = await r.json();
    $("file").replaceChildren(
      new Option(names.length ? "素材を選ぶ" : "選べる素材がありません", ""),
      ...names.map((n) => new Option(n, n)),
    );
    controls();
  } catch (e) {
    $("notice").textContent = e.message;
  }
}
$("urlForm").onsubmit = async (e) => {
  e.preventDefault();
  if (await command({ op: "add", source: $("url").value.trim() }))
    $("url").value = "";
};
$("libraryForm").onsubmit = (e) => {
  e.preventDefault();
  if ($("file").value)
    command({ op: "add", source: "library:" + $("file").value });
};
$("file").onchange = controls;
$("reload").onclick = library;
for (const op of ["skip", "stop", "clear"])
  $(op).onclick = () => {
    if (op !== "clear" || confirm("待ちキューを空にしますか？"))
      command({ op });
  };
$("lock").onclick = () =>
  command({ op: "lock", value: state.locked ? "off" : "on" });
const feed = new EventSource("/api/v1/events");
feed.onmessage = (e) => {
  connected = true;
  render(JSON.parse(e.data));
};
feed.onerror = () => {
  connected = false;
  $("connection").textContent = "再接続中";
  controls();
};
library();
