"use strict";

const livePanel = (() => {
  const by = (id) => document.getElementById(id);
  const panel = by("live"), history = by("liveOutput"), box = by("liveScroll");
  const set = (id, value) => {
    const node = by(id);
    if (node.textContent !== value) node.textContent = value;
  };
  const labels = {thinking: "Thinking", text: "Текст", tool: "Инструмент"};
  const age = (ms) => {
    const s = Math.floor(Math.max(0, ms) / 1000);
    return s < 60 ? s + " с" : Math.floor(s/60) + " мин " + String(s%60).padStart(2, "0") + " с";
  };
  const bars = Array.from({length: 30}, () => by("traffic").appendChild(document.createElement("i")));
  let key = "", turn = 0, after = 0, data, group, timer, controller;
  let follow = true, offline = false, waitingForWorker = false, frozenAt = null;
  const requests = new Map();
  function clearFeed() {
    requests.clear();
    delivered.clear();
    group = null;
    history.replaceChildren();
    by("toEnd").hidden = follow = true;
  }
  function scroll() {
    box.scrollTop = box.scrollHeight;
    by("toEnd").hidden = follow = true;
  }
  box.onscroll = () => {
    follow = box.scrollHeight - box.clientHeight - box.scrollTop < 28;
    by("toEnd").hidden = follow;
  };
  by("toEnd").onclick = scroll;
  function expand(on) {
    panel.classList.toggle("expanded", on);
    document.body.classList.toggle("liveExpanded", on);
    const button = by("liveExpand");
    button.setAttribute("aria-pressed", String(on));
    button.title = on ? "Вернуть размер" : "Развернуть";
    button.setAttribute("aria-label", button.title);
    if (on) fold(false);
    if (follow) scroll();
  }
  function fold(on) {
    if (on && panel.classList.contains("expanded")) expand(false);
    by("liveBody").hidden = on;
    const button = by("liveFold");
    button.setAttribute("aria-expanded", String(!on));
    button.title = on ? "Показать ход" : "Свернуть";
    button.setAttribute("aria-label", button.title);
    if (!on && follow) scroll();
  }
  by("liveExpand").onclick = () => expand(!panel.classList.contains("expanded"));
  by("liveFold").onclick = () => fold(!by("liveBody").hidden);
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && panel.classList.contains("expanded")) expand(false);
  });

  const delivered = new Map();
  const recordFor = (start) => rows.findLast((x) => x.start === start);
  function node(parent, tag, cls, text) {
    const n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text != null) n.textContent = text;
    parent.append(n);
    return n;
  }
  function requestBlock(start) {
    if (requests.has(start)) return requests.get(start);
    const block = document.createElement("details");
    block.className = "liveRequest";
    const next = [...requests.values()].filter(x=>x.start>start).sort((a,b)=>a.start-b.start)[0];
    history.insertBefore(block,next?.block || null);
    const summary=node(block,"summary");
    const no=node(summary,"b"), label=node(summary,"span");
    node(summary,"time","",time(start));
    summary.onclick = () => {
      if (!block.open) {
        follow = false;
        by("toEnd").hidden = false;
      }
    };
    const entry={block,no,label,start,active:null,raw:[],view:node(block,"section","reqContent"),dirty:true};
    requests.set(start,entry);
    return entry;
  }

  const fieldNames = {
    file_path:"Файл", content:"Содержимое", command:"Команда", description:"Описание",
    old_string:"Было", new_string:"Стало", offset:"Начальная строка", limit:"Число строк"
  };
  function pretty(v) {
    return typeof v==="string" ? v : JSON.stringify(v,null,2);
  }
  function showResult(parent, value) {
    if (Array.isArray(value)) {
      for (const part of value) {
        if (part?.type==="text") node(parent,"pre","",part.text);
        else if (part?.type==="image" && part.source?.type==="base64" &&
                 ["image/jpeg","image/png","image/webp","image/gif"].includes(part.source.media_type)) {
          const image=node(parent,"img");
          image.alt="Изображение в результате";
          image.loading="lazy";
          image.src="data:"+part.source.media_type+";base64,"+part.source.data;
        } else node(parent,"pre","",pretty(part));
      }
    } else node(parent,"pre","",pretty(value) || "Пустая строка");
  }
  function renderTool(parent, call, converted, sent) {
    const card=node(parent,"section","toolPanel");
    const title=node(card,"div","toolHeader");
    node(title,"b","",call.name || "Инструмент");
    node(title,"span","",call.pending ? "Формируется" : converted ? "Из DSML" : "Штатный вызов");
    const fields=node(card,"div","toolFields");
    const keys=Object.keys(call.input || {});
    const order=["file_path","description","command","old_string","new_string"];
    const priority=k=>order.includes(k)?order.indexOf(k):order.length;
    for (const k of keys.sort((a,b)=>priority(a)-priority(b))) {
      const row=node(fields,"div","arg");
      if (k==="old_string" || k==="new_string") row.classList.add(k);
      const caption=Object.hasOwn(fieldNames,k) ? fieldNames[k] : k;
      node(row,"span","",caption).title=k;
      node(row,"pre","",pretty(call.input[k]));
    }
    if (!keys.length) node(fields,"div","muted",call.pending?"Получаем аргументы…":"Без аргументов");
    if (sent) {
      const detail=node(card,"details","toolResult"+(sent.error?" failed":""));
      const button=node(detail,"summary");
      const next=recordFor(sent.sent);
      const dest=next?.no || sent.to;
      node(button,"b","",sent.error?"Ошибка для модели":"Результат для модели");
      node(button,"span","",dest ? "в №"+dest : time(sent.sent));
      const body=node(detail,"div","resultBody");
      const meta="Исходящий запрос прокси";
      node(body,"small","",meta+" · "+time(sent.sent));
      showResult(body,sent.result);
      button.onclick=()=>{if(!detail.open){follow=false;by("toEnd").hidden=false;}};
    } else if (!call.pending) {
      node(card,"div","pendingResult","Отправка результата пока не подтверждена");
    }
  }

  // This view never executes markup. Only the proxy trace confirms a recovery.
  function displayParts(entry, confirmed, pending) {
    const parts=[];
    for (const part of entry.raw) {
      if (part.type==="tool_use") {
        let input;
        try {input=JSON.parse(part.value || "{}");} catch {}
        parts.push({type:"tool_use",id:part.id,name:part.name,input,pending:!input||(!part.value && pending)});
        continue;
      }
      const mark=part.value.indexOf("<｜DSML｜ calls>");
      if (mark<0 || (!pending && !confirmed)) {
        parts.push({type:part.type,[part.type]:part.value});
        continue;
      }
      if (mark>0) parts.push({type:part.type,[part.type]:part.value.slice(0,mark)});
      if (entry.converted) {parts.push(...entry.converted);continue;}
      const segments=part.value.slice(mark).split('<｜DSML｜ invoke name="').slice(1);
      if (!segments.length) parts.push({type:"tool_use",name:"DSML",pending:true});
      for (const segment of segments) {
        const name=segment.split('">')[0];
        const input=Object.create(null);
        for (const m of segment.matchAll(/<｜DSML｜ parameter name="([^"]+)" string="(true|false)">([\s\S]*?)(?:<\/｜DSML｜ parameter>|$)/gu)) {
          input[m[1]]=m[3];
          if (m[2]==="false") {try {input[m[1]]=JSON.parse(m[3]);} catch {}}
        }
        parts.push({type:"tool_use",name,input,pending:!confirmed});
      }
    }
    return parts;
  }

  function identifyRequests(r) {
    for (const entry of requests.values()) {
      const current=entry.start===r.start;
      if (current!==entry.active) {
        entry.block.classList.toggle("current",current);
        entry.block.open = current || (entry.active===true && !follow);
        entry.active=current;
      }
      const record=recordFor(entry.start);
      const converted=Boolean(entry.converted || record?.dsml || (current && r.dsml));
      const number=record ? "№"+record.no : "Запрос";
      if(entry.no.textContent!==number)entry.no.textContent=number;
      const pending=current && !r.end;
      const state=converted+"-"+pending;
      if(!entry.dirty && entry.state===state) continue;
      entry.dirty=false;
      entry.state=state;
      const keep=[...entry.view.querySelectorAll("details")].map(x=>x.open);
      entry.view.replaceChildren();
      const names=[];
      for (const p of displayParts(entry,converted,pending)) {
        if(p.type==="tool_use"){
          const wire=delivered.get(p.id);
          renderTool(entry.view,wire || p,converted,wire);
          names.push((converted ? "DSML " : "")+(p.name || "Инструмент"));
        } else if(p[p.type]?.trim()){
          const row=node(entry.view,"div","liveBlock "+p.type);
          const title=node(row,"div");
          const name=node(title,"b","",labels[p.type]);
          if (p.type==="text") name.title="Блок text от модели. Может быть промежуточным сообщением.";
          node(title,"time","",time(entry.start));
          node(row,"pre","",p[p.type]);
          names.push(labels[p.type]);
        }
      }
      if (converted && entry.raw.length) {
        const raw=node(entry.view,"details","rawMarkup");
        node(raw,"summary","","Исходный DSML");
        node(raw,"pre","",entry.raw.map(x=>x.value).join("").split("<｜DSML｜ calls>").slice(1).map(s=>"<｜DSML｜ calls>"+s).join(""));
      }
      entry.view.querySelectorAll("details").forEach((el,i)=>{el.open=!!keep[i]});
      entry.label.textContent=names.join(" + ") || "Пустой ответ";
      entry.block.classList.toggle("recovered",converted);
    }
  }

  function append(piece) {
    if (piece.kind==="converted") {
      const entry=requestBlock(piece.start);
      entry.converted=JSON.parse(piece.text);
      entry.dirty=true;
      return;
    }
    if (piece.kind==="result") {
      const call=JSON.parse(piece.text);
      delivered.set(call.id,{...call,source:"proxy",sent:piece.start});
      for(const entry of requests.values()){
        if([entry.raw,entry.converted].some(list=>list?.some(p=>p.id===call.id)))entry.dirty=true;
      }
      return;
    }
    if (!Object.hasOwn(labels,piece.kind)) return;
    const entry=requestBlock(piece.start);
    if(!group || group.kind!==piece.kind || group.start!==piece.start || piece.name) {
      group={id:piece.id,kind:piece.kind,start:piece.start,type:piece.kind==="tool"?"tool_use":piece.kind,name:piece.name,value:""};
      entry.raw.push(group);
    }
    group.value+=piece.text;
    entry.dirty=true;
  }

  function paint() {
    if (!key || !session) return;
    const measured = rows.findLast((r) => !r.end && !r.unresolved) || rows.at(-1);
    const r = data?.current || measured;
    if (!r) { panel.hidden = true; return; }
    panel.hidden = false;
    identifyRequests(r);
    const row = data ? rows.findLast((x) => x.id === r.id && Math.abs(x.start - r.start) < 1500) : measured;
    const p = r.progress || {}, now = frozenAt || Date.now(), when = r.end || now;
    const idle = p.content ? when - p.content : when - r.start;
    const stale = idle > 5000;
    const last = (t) => t ? (r.end ? time(t) : age(now-t) + " назад") : "—";
    set("liveNo", row ? "#" + row.no : time(r.start));
    set("liveElapsed", age(when - r.start));
    const first=p.firstContent;
    const known=first || (!waitingForWorker && !p.content && !r.end);
    set("liveQueue", known ? duration(Math.max(0,(first || when)-r.start)) : "—");
    set("liveGeneration",first ? duration(Math.max(0,when-first)) : "—");
    let state, kind = "wait";
    if (paused) { state = "Пауза"; kind = "idle"; }
    else if (offline) state = "Нет связи с прокси";
    else if (waitingForWorker && !r.end) state = "Запрос начат до обновления";
    else if (r.queued && !r.end) state = "Ждём свободный слот";
    else if (r.status >= 400) state = "HTTP " + r.status;
    else if (r.end && r.stream && r.status === 200 && r.progress && !p.finished && !r.stop && !row?.stop) state = "Нет финала потока";
    else if (r.end) { state = r.dsml ? "Восстановлен вызов " + (row?.tool || "из DSML") : "Запрос завершён"; kind = "idle"; }
    else if (!r.first) state = "Ждём заголовки";
    else if (!p.content) state = "Ждём первый фрагмент";
    else if (stale) state = "Без новых фрагментов · " + age(idle);
    else { state = "Идёт ответ"; kind = "flow"; }
    panel.dataset.phase = kind;
    set("liveState",state);
    by("copiesLine").hidden = !r.parallel;
    set("liveCopies",r.winner ? "Выбран №" + r.winner + " из " + r.parallel :
      r.parallel>1 ? (r.end ? "Нет ответа" : (r.activeCopies||0) + " из " + r.parallel) :
      "Один поток");
    set("liveBytes",num(p.bytes || 0));
    set("lastPacket",last(p.last));
    set("lastPiece",p.content ? last(p.content) : "Ещё нет");
    by("signalsLine").hidden = !p.signals;
    set("liveSignals",num(p.signals || 0) + " · " + num(p.signalBytes || 0) + " Б");
    set("thinkingCount",num(p.thinking ?? r.thinking ?? 0));
    set("textCount",num(p.text ?? r.answer ?? 0));
    set("toolCount",num(p.args || 0));
    const sec = Math.floor(when / 1000), series = Array(30).fill(0);
    for (const m of data?.activity || []) {
      const i = m.second - sec + 29;
      if (i>=0 && i<30) series[i] = m.bytes;
    }
    const peak = Math.max(1,...series);
    bars.forEach((b,i) => {
      b.style.height = (series[i] ? Math.max(12,100*series[i]/peak) : 6) + "%";
      b.classList.toggle("signal", !!series[i]);
      b.title = time((sec-29+i)*1000) + " · " + num(series[i]) + " Б";
    });
    const speed = Math.round(series.slice(-6,-1).reduce((a,b)=>a+b,0)/5);
    set("liveRate",r.end || !data ? "30 с" : num(speed) + " Б/с");
    const waiting = ![...requests.values()].some(e=>e.active && (e.parts?.length || e.raw.length));
    const wait = by("liveWait");
    wait.hidden = !waiting;
    wait.classList.toggle("inline", requests.size>0);

    if (waiting) {
      const line = waitingForWorker && !r.end ? "Сбор текста начнётся со следующего запроса" :
        r.end ? (r.tool || state) : r.queued ? "Ждём свободный слот" :
        group && row ? "Запрос №" + row.no + " · " + time(r.start) :
        p.content ? "Данные поступают" : r.first ? "Ожидание ответа AUDN" : "Запрос отправлен в AUDN";
      set("liveWaitTitle",line);
      let hint = r.first ? "HTTP " + r.status : "Ждём ответа сервера";
      if (r.queued && !r.end) hint = "Три слота заняты";
      else if (waitingForWorker && !r.end) hint = "Показаны данные на момент смены обработчика";
      else if (p.signals && p.signalBytes === p.bytes) hint += " · только служебные события";
      else if (p.content && !data) hint += " · текст появится со следующего запроса";
      else if (!p.content && p.bytes) hint += " · пока без текста и аргументов";
      if (r.rejected) hint += " · HTTP 429 × " + r.rejected;
      if (r.yielded) hint += " · уступили слотов " + r.yielded;
      set("liveWaitInfo",hint);
    }
    if (follow && !by("liveBody").hidden) scroll();
  }

  function stop() {
    clearTimeout(timer);
    controller?.abort();
    controller = null;
  }
  async function poll() {
    if (!key || paused || controller) return;
    const local = controller = new AbortController();
    let delay = 300;
    try {
      const res = await fetch("/api/live", {
        headers:{"X-Warlock":"dashboard","X-Session":key,"X-Turn":String(turn),"X-After":String(after)},
        cache:"no-store",signal:local.signal
      });
      if (!res.ok) throw Error(res.status);
      const result = res.status === 204 ? null : await res.json();
      if (controller !== local) return;
      offline = false;
      waitingForWorker = !result;
      if (result) {
        if (result.reset || result.turn !== turn) {
          clearFeed();
          if (result.trimmed) history.append("Показана последняя часть хода");
        }
        data = result;
        turn = result.turn;
        after = result.after;
        for (const piece of result.pieces) append(piece);
        if (result.more) delay = 0;
      } else {
        if(data)clearFeed();
        data = null;
        after = turn = 0;
        delay = 800;
      }
    } catch (e) {
      if (controller !== local) return;
      offline = true;
      delay = 1000;
    } finally {
      if (controller === local) {
        controller = null;
        paint();
        timer = setTimeout(poll,document.hidden ? 1800 : delay);
      }
    }
  }

  return {
    select(s) {
      const next = s?.active ? s.key : "";
      if (next !== key) {
        stop();
        key = next;
        turn = after = 0;
        data = null;
        offline = waitingForWorker = false;
        clearFeed();
        expand(false);
        if (key) poll();
      }
      if (!key) panel.hidden = true;
      else paint();
    },
    pause(){frozenAt = Date.now();stop();paint();},
    resume(){frozenAt = null;poll();}
  };
})();
