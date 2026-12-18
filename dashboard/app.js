const $ = (id) => document.getElementById(id);
const palette = {
  mint: "#57e4c1",
  purple: "#a398ff",
  blue: "#77b7ff",
  orange: "#ffb575",
};
const icons = {
  folder: "M3 19V5h6l2 3h10v11z M3 11h18",
  down: "m6 9 6 6 6-6",
  pause: "M8 5v14M16 5v14",
  play: "M7 4v16l12-8z",
  asc: "M4 6h10M4 11h7M4 16h4M18 5v14m-4-4 4 4 4-4",
  desc: "M4 6h4M4 11h7M4 16h10M18 19V5m-4 4 4-4 4 4",
  flow: "M2 12h5l3-9 4 18 3-9h5",
  database:
    "M4 6a8 3 0 1 0 16 0 8 3 0 1 0-16 0v12a8 3 0 0 0 16 0V6M4 12a8 3 0 0 0 16 0",
  clock: "M12 3a9 9 0 1 0 0 18 9 9 0 1 0 0-18M12 7v5l4 2",
  right: "M3 12h18m-6-6 6 6-6 6",
};
const icon = (name, size = 17) =>
  `<svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="${
    name === "pause" ? 3 : 1.75
  }" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="${
    icons[name]
  }"/></svg>`;
const escapeText = (s) =>
  String(s).replace(/[&<>"']/g, (c) => "&#" + c.charCodeAt(0) + ";");
const num = (n) =>
  n == null
    ? "—"
    : Number(n).toLocaleString("ru-RU", { maximumFractionDigits: 1 });
const time = (t) => new Date(t).toLocaleTimeString("ru-RU", { hour12: false });
const duration = (ms) =>
  ms == null
    ? "—"
    : ms < 1000
    ? ms + " мс"
    : ms < 60000
    ? num(ms / 1000) + " с"
    : Math.floor(ms / 60000) + "м " + Math.floor((ms / 1000) % 60) + "с";
const elapsed = (r) => (r.end == null ? null : Math.max(0, r.end - r.start));
const pct = (r) =>
  r.tokens ? Math.round((100 * r.cached) / r.tokens) + "%" : "—";
const sum = (rows, key) => rows.reduce((v, r) => v + (r[key] || 0), 0);
const incompleteStream = (r) => r.end && r.stream && r.status === 200 &&
  r.progress && !r.progress.finished && !r.stop;
const flagged = (r) =>
  r.dsml > 0 || r.empty || r.echo || r.retry || r.unresolved || r.status >= 400 ||
  r.rejected > 0 || incompleteStream(r);
const brief = (r) =>
  r.status >= 400
    ? "HTTP " + r.status
    : incompleteStream(r)
    ? "Нет финала потока"
    : r.empty
    ? "Пустой ответ"
    : r.tool ||
      r.stop ||
      (r.end
        ? "HTTP " + (r.status || "—")
        : r.unresolved
        ? "Нет итога"
        : r.first && !r.progress?.content ? "Ждём ответ" : "В процессе");
let session, rows = [], selected = null, mode = "tokens", paused = false, flags = false,
    desc = true, stamp = 0, token = 0, lastPayload, hadTraffic = false, copied;
const base = location.origin;
const mac = navigator.platform.startsWith("Mac");
const terminal = `/bin/zsh -f -c '
  unset ANTHROPIC_AUTH_TOKEN CLAUDE_CODE_OAUTH_TOKEN ANTHROPIC_CUSTOM_HEADERS
  unset CLAUDE_CODE_USE_BEDROCK CLAUDE_CODE_USE_VERTEX CLAUDE_CODE_USE_FOUNDRY
  export ANTHROPIC_BASE_URL="${base}" ANTHROPIC_MODEL=warlock
  export ANTHROPIC_DEFAULT_OPUS_MODEL=warlock ANTHROPIC_DEFAULT_SONNET_MODEL=warlock
  export ANTHROPIC_DEFAULT_HAIKU_MODEL=warlock CLAUDE_CODE_SUBAGENT_MODEL=warlock
  unset ANTHROPIC_API_KEY
  IFS= read -rs "ANTHROPIC_API_KEY?AUDN API key: " || exit 1
  echo
  [[ -n $ANTHROPIC_API_KEY ]] || exit 1
  export ANTHROPIC_API_KEY
  exec claude --model warlock
'`;
const ps = `& {
  $names = 'ANTHROPIC_API_KEY','ANTHROPIC_BASE_URL','ANTHROPIC_AUTH_TOKEN','CLAUDE_CODE_OAUTH_TOKEN','ANTHROPIC_MODEL','ANTHROPIC_DEFAULT_OPUS_MODEL','ANTHROPIC_DEFAULT_SONNET_MODEL','ANTHROPIC_DEFAULT_HAIKU_MODEL','CLAUDE_CODE_SUBAGENT_MODEL'
  $clear = 'CLAUDE_CODE_USE_BEDROCK','CLAUDE_CODE_USE_VERTEX','CLAUDE_CODE_USE_FOUNDRY','ANTHROPIC_CUSTOM_HEADERS'
  $names += $clear
  $saved = @{}
  foreach ($n in $names) { $saved[$n] = [Environment]::GetEnvironmentVariable($n) }
  try {
    $secret = Read-Host 'AUDN API key' -AsSecureString
    if (!$secret.Length) { return }
    $env:ANTHROPIC_API_KEY = [Net.NetworkCredential]::new('', $secret).Password
    $env:ANTHROPIC_BASE_URL = '${base}'
    $env:ANTHROPIC_AUTH_TOKEN = $null
    $env:CLAUDE_CODE_OAUTH_TOKEN = $null
    foreach ($n in $clear) { [Environment]::SetEnvironmentVariable($n, $null) }
    foreach ($n in $names[4..8]) { [Environment]::SetEnvironmentVariable($n, 'warlock') }
    claude --model warlock
  } finally {
    foreach ($n in $names) { [Environment]::SetEnvironmentVariable($n, $saved[$n]) }
    if ($secret) { $secret.Dispose() }
  }
}`;
function showClient(which){
  for(const button of $("clients").children) button.setAttribute("aria-pressed", String(button.dataset.client===which));
  const claude=which==="claude";
  $("address").textContent=claude ? (mac ? terminal : ps) : base + (which==="openai"?"/v1":"");
  $("instructions").textContent=claude
    ? "Вставь команду в " + (mac ? "Терминал" : "PowerShell") + " в папке проекта. Введи ключ AUDN, когда появится запрос. Для вызовов инструментов оставь подтверждения включёнными."
    : "Укажи этот Base URL в клиенте, выбери модель warlock и введи API-ключ AUDN.";
  $("copyLabel").textContent=claude ? (mac ? "Команда для Терминала" : "Команда для PowerShell") : "Копировать";
}
$("clients").onclick=e=>{if(e.target.dataset.client)showClient(e.target.dataset.client)};
$("copy").onclick=async()=>{
  const text=$("address").textContent;
  try {
    await navigator.clipboard.writeText(text);
    $("copyLabel").textContent="Скопировано";
  }catch{
    const rng=document.createRange(); rng.selectNodeContents($("address"));
    const selection=getSelection();selection.removeAllRanges();selection.addRange(rng);
    $("copyLabel").textContent=mac ? "⌘C" : "Ctrl+C";
  }
  clearTimeout(copied);
  copied=setTimeout(()=>showClient($("clients").querySelector('[aria-pressed=true]').dataset.client),1800);
};
function setup(open){
  $("setup").hidden=!open;
  $("connect").setAttribute("aria-expanded",String(open));
}
$("connect").onclick=()=>setup($("setup").hidden);
showClient("anthropic");
const parallel = $("parallel");
let appliedLimit, savingLimit = false, limitVersion = 0;
function showLimit(message = "", error = false) {
  for (const input of parallel.elements) input.checked = Number(input.value) === appliedLimit;
  parallel.disabled = !appliedLimit;
  $("parallelNote").classList.toggle("error", error);
  $("parallelNote").textContent = message || ["", "без дублей", "два запроса", "три запроса"][appliedLimit];
}
async function syncLimit(value) {
  if (savingLimit) return;
  const version = ++limitVersion;
  const options = {headers: {"X-Warlock":"dashboard"}, cache:"no-store", signal:AbortSignal.timeout(3000)};
  if (value) {
    savingLimit = true;
    parallel.disabled = true;
    $("parallelNote").textContent = "Сохранение…";
    options.method = "PUT";
    options.headers["Content-Type"] = "application/json";
    options.body = value;
  }
  try {
    const res = await fetch("/api/parallel", options);
    if (!res.ok) throw Error(res.status);
    const count = await res.json();
    if (version !== limitVersion) return;
    if (![1,2,3].includes(count) || (value && count !== Number(value))) throw Error("limit");
    appliedLimit = count;
    showLimit();
  } catch {
    if (version === limitVersion) showLimit(value ? "Не сохранено" : "Нет связи", true);
  } finally {
    if (value) savingLimit = false;
  }
}
parallel.onchange = (e) => syncLimit(e.target.value);
syncLimit();
window.addEventListener("focus", () => syncLimit());
setInterval(() => { if (!document.hidden) syncLimit(); }, 5000);

function status(text, cls = "") {
  $("status").className = cls;
  $("status").textContent = text;
}
function spark(arr, key, col) {
  key = "spark-" + key;
  const max = Math.max(1, ...arr),
    p = arr.map((v, i) => [
      (i * 120) / Math.max(1, arr.length - 1),
      34 - (30 * v) / max,
    ]);
  if (p.length < 2) return "";
  const d = "M" + p.map((a) => a.map((v) => v.toFixed(1)).join(",")).join(" L");
  return `<svg class="spark" viewBox="0 0 120 40" preserveAspectRatio="none" aria-hidden="true">
  <defs><linearGradient id="${key}" x1="0" x2="0" y1="0" y2="1"><stop stop-color="${col}" stop-opacity=".26"/><stop offset="1" stop-color="${col}" stop-opacity="0"/></linearGradient></defs>
  <path d="${d} L120 40 L0 40Z" fill="url(#${key})"/><path d="${d}" stroke="${col}" stroke-width="1.7" fill="none" stroke-linejoin="round" stroke-linecap="round"/></svg>`;
}
function metric(key, label, value, caption, data, color) {
  return `<div class="metric" style="--accent:${color}"><div class="stat">${icon(
    key
  )}${label}</div><div class="value">${value}</div><div class="sub">${caption}</div>${spark(
    data.slice(-36),
    key,
    color
  )}</div>`;
}
function metrics() {
  const done = rows.filter((r) => r.end),
    inRows = done.filter((r) => r.tokens),
    dur = done.map(elapsed).sort((a, b) => a - b);
  const med = dur.length
    ? (dur[(dur.length - 1) >> 1] + dur[dur.length >> 1]) / 2
    : null;
  const hits = sum(inRows, "cached"),
    total = sum(inRows, "tokens");
  const s = session;
  const frequency = rows.map(
    (r) =>
      rows.filter((x) => x.start >= r.start - 60000 && x.start <= r.start)
        .length
  );
  $("metrics").innerHTML =
    metric(
      "flow",
      "Запросы",
      num(s.requests),
      num(s.changed) + " с переносом",
      frequency,
      palette.blue
    ) +
    metric(
      "database",
      "Кэш входа",
      total ? num((100 * hits) / total) + "<small> %</small>" : "—",
      inRows.length
        ? inRows.filter((r) => r.cached).length +
            " из " +
            inRows.length +
            " с кэшем"
        : "Нет данных usage",
      inRows.map((r) => (100 * r.cached) / r.tokens),
      palette.mint
    ) +
    metric(
      "clock",
      "Медиана ответа",
      med == null ? "—" : num(med / 1000) + "<small> с</small>",
      num(done.length) + " завершено",
      done.map(elapsed),
      palette.orange
    );
}
function series(r) {
  if (mode === "tokens")
    return r.tokens != null ? [r.cached, r.tokens - r.cached] : [];
  if (mode === "thinking")
    return r.thinking != null && (r.end || r.progress?.content) ? [r.thinking] : [];
  if (!r.end) return [];
  const first = r.progress?.firstContent;
  return first ? [Math.max(0,first - r.start)/1000,Math.max(0,r.end - first)/1000] :
    [0,0,elapsed(r)/1000];
}
function pick() {
  return rows.find((r) => r.start === selected) || rows.at(-1);
}
function plot() {
  if (!session) return;
  const modes = {
    tokens: ["Входные токены", "Из кэша", "Новые"],
    thinking: ["Длина thinking", "Символы"],
    time: ["Время, с", "Ожидание", "Генерация", "Без разбивки"],
  };
  const colors =
    mode === "tokens"
      ? [palette.mint, palette.purple]
      : mode === "time" ? [palette.blue,palette.mint,"#65758c"] : [palette.purple];
  const [title, ...labels] = modes[mode];
  $("chartTitle").textContent = title;
  $("range").textContent = rows.length
    ? time(rows[0].start) + " – " + time(rows.at(-1).start)
    : "";
  for (const b of $("tabs").children) {
    b.classList.toggle("on", b.dataset.mode === mode);
    b.setAttribute("aria-pressed", String(b.classList.contains("on")));
  }
  $("legend").innerHTML =
    labels
      .map((v, i) => `<span><b style="background:${colors[i]}"></b>${v}</span>`)
      .join("") +
    (rows.some(flagged)
      ? '<span><b style="background:' +
        palette.orange +
        ';border-radius:50%"></b>Событие</span>'
      : "");
  const box = $("plot"),
    W = box.clientWidth,
    H = box.clientHeight,
    L = W < 500 ? 34 : 49,
    top = 10,
    h = H - 35;
  if (W <= L || h <= 0) return;
  const values = rows.map(series);
  if (!values.some((v) => v.length)) {
    box.innerHTML = '<div class="blank">' +
      (mode === "time" ? "Пока нет завершённых запросов" :
       mode === "tokens" ? "Нет данных о токенах" : "Нет данных о thinking") +
      (mode !== "time" && rows.some((r) => r.end) ? ' · <button type="button">Показать время</button>' : '') + "</div>";
    const action = box.querySelector("button");
    if (action) action.onclick = () => { mode = "time"; plot(); };
    return;
  }
  const max = Math.max(1, ...values.map((v) => v.reduce((a, b) => a + b, 0)));
  const scale = 10 ** Math.floor(Math.log10(max / 4)),
    step = Math.ceil(max / 4 / scale) * scale;
  const slot = (W - L) / Math.max(1, values.length),
    width = Math.min(43, slot * 0.72),
    skip = Math.max(1, Math.ceil(39 / slot));
  let svg = `<svg viewBox="0 0 ${W} ${H}" role="group">`;
  for (let i = 0; i < 5; i++) {
    const y = top + h - (i * h) / 4,
      tick = i * step;
    svg += `<text x="${L - 9}" y="${y + 4}" text-anchor="end">${
      tick >= 1000 ? num(tick / 1000) + "k" : num(tick)
    }</text><line x1="${L}" y1="${y}" x2="${W}" y2="${y}" stroke="#2b3443" stroke-dasharray="${
      i ? "3 4" : "0"
    }"/>`;
  }
  values.forEach((v, i) => {
    const x = L + (i + 0.5) * slot,
      r = rows[i],
      y0 = top + h,
      sel = r === pick(),
      radius = Math.min(4, width / 3);
    let y = y0;
    svg += `<g data-index="${i}" role="button" aria-label="Запрос ${
      r.no
    }" tabindex="0" class="${sel ? "sel" : ""}"><rect class="hover" x="${
      x - slot * 0.49
    }" y="0" width="${slot * 0.98}" height="${
      h + 18
    }" rx="4" fill="#ffffff0e"/>`;
    v.forEach((n, j) => {
      const bh = (h * n) / (4 * step);
      y -= bh;
      if (bh > 0)
        svg += `<rect class="bar" x="${
          x - width / 2
        }" y="${y}" width="${width}" height="${bh}" fill="${
          colors[j]
        }" rx="${Math.min(radius, bh / 2)}" opacity="${sel ? 1 : 0.86}"/>`;
    });
    if (!v.length)
      svg += `<rect x="${x - width / 2}" y="${
        y - 5
      }" fill="#536176" width="${width}" height="5" rx="2"/>`;
    if (flagged(r))
      svg += `<circle cx="${x}" cy="${y - 6}" r="3" fill="${palette.orange}"/>`;
    if (i % skip === 0)
      svg += `<text x="${x}" y="${H - 2}" text-anchor="middle">${r.no}</text>`;
    svg += `<rect x="${
      x - slot / 2
    }" width="${slot}" height="${H}" fill="transparent"/></g>`;
  });
  box.innerHTML = svg + "</svg>";
}
function table() {
  let list = rows.filter((r) => !flags || flagged(r));
  if (desc) list.reverse();
  $("count").textContent = list.length;
  $("noRows").hidden = !!list.length;
  $("flags").textContent = "События · " + rows.filter(flagged).length;
  $("flags").classList.toggle("on", flags);
  $("sort").innerHTML = icon(desc ? "asc" : "desc");
  $("rows").innerHTML = list
    .map(
      (r) =>
        `<tr tabindex="0" class="${
          pick() === r ? "selected" : ""
        }" data-index="${rows.indexOf(r)}"><td>${r.no}</td><td>${time(
          r.start
        )}</td><td><span class="badge ${
          flagged(r) ? "alert" : !r.end ? "live" : r.tool ? "" : "ok"
        }" title="${escapeText(brief(r))}">${
          r.dsml ? "DSML " + (r.tool ? escapeText(r.tool) : "× " + num(r.dsml)) : escapeText(brief(r))
        }${r.echo ? " · эхо" : r.retry ? " · повтор" : ""}</span></td><td>${num(r.thinking)}</td><td style="color:${
          r.cached ? "var(--teal)" : "var(--muted)"
        }">${pct(r)}</td><td>${duration(elapsed(r))}</td></tr>`
    )
    .join("");
}
function detail() {
  const r = pick();
  if (!r) {
    $("detail").innerHTML = '<div class="blank">Выбери запрос</div>';
    return;
  }
  const row = (k, v) =>
    `<div class="row"><span>${k}</span><strong>${v}</strong></div>`;
  const warn = (t) => `<div class="alertline">${t}</div>`;
  const note = r.replayed == null ? "—" : r.replayed;
  const open = !r.end && !r.unresolved && session.active;
  const api = r.path?.includes("/chat/") ? "reasoning" : "thinking";
  let html = `<div class="head"><h2>Запрос <span style="color:var(--teal)">#${
    r.no
  }</span></h2><span class="badge ${
    flagged(r) ? "alert" : open ? "live" : "ok"
  }">${escapeText(brief(r))}</span></div>
  <div class="route"><div><small>До прокси</small><code>${num(
    r.notes
  )} × ${api}</code></div>${icon("right", 22)}
  <div><small>Перенесено</small><code>${note} × text</code></div></div>`;
  if (r.empty) html += warn("Ответ завершён без текста и вызова инструмента.");
  if (r.retry)
    html += warn(
      "Клиент добавил просьбу дать видимый ответ после пустого хода."
    );
  if (incompleteStream(r)) html += warn("Соединение закрыто. Прокси не получил завершающее событие потока.");
  else if (r.unresolved) html += warn("В журнале нет завершения ответа.");
  if (r.queued && !r.end) html += row("Доступ к AUDN","Ждём свободный слот");
  if (r.admitted-r.start>=100) html += row("До отправки в AUDN", duration(r.admitted-r.start));
  if (r.parallel) {
    const winner = r.winner ? " · выбран №" + num(r.winner) : "";
    html += row("Потоки AUDN",num(r.parallel) + winner);
    if (r.yielded) html += row("Уступили слотов", num(r.yielded));
    if (r.rejected) html += row("Отказы HTTP 429", num(r.rejected));
  }
  html += row(
    "История",
    num(r.messages) + " сообщ. · " + escapeText(r.effort || session.mode)
  );
  if (r.end && r.tokens == null)
    html += warn("Есть только HTTP-запись. Данные о токенах недоступны.");
  html += row("Вход / из кэша", num(r.tokens) + " / " + num(r.tokens == null ? null : r.cached));
  html += row("Выход", r.output == null ? "—" : num(r.output) + " ток.");
  html += row(
    "Thinking",
    r.thinking == null || (!r.end && !r.progress?.content) ? "—" : num(r.thinking) + " симв."
  );
  html += row(
    "Время ответа",
    open ? '<span id="running"></span>' : duration(elapsed(r))
  );
  if (r.progress?.firstContent) {
    html += row("До первого фрагмента", duration(Math.max(0,r.progress.firstContent-r.start)));
    html += row("Генерация",r.end ? duration(Math.max(0,r.end-r.progress.firstContent)) : '<span id="generating"></span>');
  }
  if (r.measured) {
    if (r.dsml) html += row("Вызовы из DSML", num(r.dsml));
    html += row("HTTP · H" + num(r.id), escapeText(r.path) + " · " + (r.status || "…"));
    if (open && r.progress) {
      const p = r.progress;
      html += row("От сервера", num(p.bytes) + " Б");
      html += row("Текст / аргументы", num(p.text) + " / " + num(p.args) + " симв.");
      html += row("Последние данные", p.last ? time(p.last) : "—");
      html += row("Последний фрагмент ответа", p.content ? time(p.content) : "Ожидание");
    }
    html += row("До / после", num(r.before) + " / " + num(r.after) + " Б");
    html += row("До заголовков", r.first ? duration(r.first - r.start) : "—");
  }
  $("detail").innerHTML=html;
  tick();
}
function tick() {
  if ($("generating"))
    $("generating").textContent=duration(Math.max(0,(paused?stamp:Date.now())-pick().progress.firstContent));
  if ($("running"))
    $("running").textContent = duration(
      Math.max(0, (paused ? stamp : Date.now()) - pick().start)
    );
}
function render(){
  rows=session.rows.map(r=>({
    ...r, no:r.id, measured:true,
    thinking:r.progress?.thinking, tokens:r.progress?.input, cached:r.progress?.cache || 0,
    output:r.progress?.output,
    empty:r.end && r.progress?.finished && !r.progress?.text && !r.progress?.args && !r.progress?.tool && !r.dsml
  }));
  if (!rows.some(r=>r.start===selected))selected=null;
  status(paused?"Пауза":rows.some(r=>!r.end)?"В эфире":"Прокси запущен",paused?"idle":"");
  $("meta").textContent=location.host+"   ·   warlock   ·   replay "+session.mode;
  $("waiting").hidden=!!rows.length;
  if (!hadTraffic && rows.length) {setup(false);hadTraffic=true}
  $("dash").hidden=false;
  $("dash").classList.toggle("waiting",!rows.length);
  $("connect").hidden=!rows.length;
  livePanel.select(session);
  metrics();
  plot();
  table();
  detail();
  $("source").textContent =
    "Прокси · " +
    num(session.requests) +
    " HTTP   /   В журнале · " +
    rows.length +
    "   /   Обновление каждые 2 с";
  $("clock").textContent = "Обновлено в " + time(stamp);
}
function choose(r, scroll) {
  if (!r) return;
  $("tip").hidden = true;
  selected = r.start;
  table();
  plot();
  detail();
  if (scroll) {
    if (flags && !flagged(r)) {
      flags = false;
      table();
    }
    const tr = $("rows").querySelector(".selected");
    if (tr) {
      const el = tr.closest(".scroll");
      el.scrollTop +=
        tr.getBoundingClientRect().top -
        el.getBoundingClientRect().top -
        el.clientHeight / 2;
    }
  } else if (innerWidth < 900) $("detail").scrollIntoView({ block: "start" });
}
function eventRow(e) {
  const el = e.target.closest("[data-index]");
  return el ? rows[Number(el.dataset.index)] : null;
}
for (const id of ["rows", "plot"]) {
  $(id).onclick = (e) => choose(eventRow(e), id === "plot");
  $(id).onkeydown = (e) => {
    if (["Enter", " "].includes(e.key)) {
      e.preventDefault();
      choose(eventRow(e), id === "plot");
    }
  };
}
$("plot").onpointermove = (e) => {
  const r = eventRow(e),
    tip = $("tip");
  tip.hidden = !r;
  if (!r) return;
  tip.innerHTML = `<b>#${r.no} · ${time(r.start)}</b><br>Вход  ${num(
    r.tokens
  )}<br>Кэш  ${pct(r)}<br>Thinking  ${num(r.thinking)}<br>Время  ${duration(
    elapsed(r)
  )}`;
  tip.style.left =
    Math.max(5, Math.min(innerWidth - tip.offsetWidth - 8, e.clientX + 12)) +
    "px";
  tip.style.top =
    Math.max(
      5,
      Math.min(
        innerHeight - tip.offsetHeight - 8,
        e.clientY - tip.offsetHeight - 8
      )
    ) + "px";
};
$("plot").onpointerleave = () => ($("tip").hidden = true);
$("flags").onclick = () => {
  flags = !flags;
  table();
};
$("sort").onclick = () => {
  desc = !desc;
  table();
  document.querySelector(".scroll").scrollTop = 0;
};
$("tabs").onclick = (e) => {
  if (e.target.dataset.mode) {
    mode = e.target.dataset.mode;
    plot();
  }
};
$("pause").innerHTML = icon("pause");
$("pause").onclick = () => {
  paused = !paused;
  $("pause").innerHTML = icon(paused ? "play" : "pause");
  $("pause").title = paused
    ? "Продолжить обновление"
    : "Приостановить обновление";
  $("pause").setAttribute("aria-label", $("pause").title);
  if (paused) {
    livePanel.pause();
    token++;
    status("Пауза", "idle");
  } else { lastPayload=null; livePanel.resume(); refresh(); }
};
async function refresh() {
  if (paused) return;
  const seq = ++token;
  try {
    const res = await fetch("/api/session", {
      headers: { "X-Warlock": "dashboard" },
    });
    if (!res.ok) throw Error(res.status);
    const data = await res.json();
    if (paused || seq !== token) return;
    $("error").hidden = true;
    stamp = Date.now();
    const payload=JSON.stringify(data);
    if(payload===lastPayload && !$("status").classList.contains("error")){
      $("clock").textContent="Обновлено в "+time(stamp);
      return;
    }
    session={...data,key:"local",active:true};
    lastPayload=payload;
    render();
  } catch (err) {
    status("Нет связи", "error");
    $("error").hidden = false;
    $("error").textContent = "Сервер недоступен. Повторяем подключение…";
  }
}
new ResizeObserver(plot).observe($("plot"));
refresh();
setInterval(refresh, 2000);
setInterval(tick, 1000);
