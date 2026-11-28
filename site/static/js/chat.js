// Chat with kvaps: streams /api/chat (SSE over fetch), renders a safe
// markdown subset, adds share bars under answers the server recorded.
// Events: token {t} appends, replace {t} swaps the whole answer for the
// checked text, done {answer_id?, blocked?} ends the answer.
(function () {
  "use strict";

  var root = document.querySelector("[data-chat]");
  if (!root) return;
  var t = window.Kaas.t;
  var log = root.querySelector(".chat__log");
  var intro = root.querySelector(".chat__intro");
  var form = root.querySelector(".chat__form");
  var input = form.querySelector("textarea");
  var send = form.querySelector('button[type="submit"]');
  var KEY = window.Kaas.lang === "en" ? "kaas-chat-en" : "kaas-chat";
  var history = load();
  var busy = false;

  function load() {
    try {
      var v = JSON.parse(sessionStorage.getItem(KEY) || "[]");
      return Array.isArray(v) ? v : [];
    } catch (e) {
      return [];
    }
  }
  function save() {
    try { sessionStorage.setItem(KEY, JSON.stringify(history.slice(-40))); } catch (e) { /* ignore */ }
  }

  // ---- Markdown (escape first, then a small whitelist of constructs) ----
  function esc(s) {
    return s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;").replace(/'/g, "&#39;");
  }
  function inline(s) {
    var codes = [];
    s = s.replace(/`([^`\n]+)`/g, function (_, c) { codes.push(c); return "\u0000" + (codes.length - 1) + "\u0000"; });
    s = esc(s);
    s = s.replace(/\[([^\]\n]+)\]\((https?:\/\/[^\s)]+)\)/g, function (_, t, u) {
      return '<a href="' + u + '" rel="nofollow noopener" target="_blank">' + t + "</a>";
    });
    s = s.replace(/(^|[\s(])(https?:\/\/[^\s<)]+[^\s<).,;:!?])/g, function (_, pre, u) {
      return pre + '<a href="' + u + '" rel="nofollow noopener" target="_blank">' + u + "</a>";
    });
    s = s.replace(/\*\*([^*\n]+)\*\*/g, "<strong>$1</strong>");
    s = s.replace(/(^|[^*\w])\*([^*\n]+)\*(?!\w)/g, "$1<em>$2</em>");
    s = s.replace(/\u0000(\d+)\u0000/g, function (_, i) { return "<code>" + esc(codes[Number(i)]) + "</code>"; });
    return s;
  }
  function blocks(text) {
    var out = [];
    var lines = text.split("\n");
    var para = [];
    var list = null;
    function flushPara() {
      if (para.length) out.push("<p>" + para.map(inline).join("<br>") + "</p>");
      para = [];
    }
    function flushList() {
      if (list) out.push("<" + list.tag + ">" + list.items.map(function (i) { return "<li>" + inline(i) + "</li>"; }).join("") + "</" + list.tag + ">");
      list = null;
    }
    lines.forEach(function (line) {
      var ul = /^\s*[-*•]\s+(.*)$/.exec(line);
      var ol = /^\s*\d+[.)]\s+(.*)$/.exec(line);
      var h = /^#{1,6}\s+(.*)$/.exec(line);
      if (!line.trim()) { flushPara(); flushList(); return; }
      if (ul || ol) {
        flushPara();
        var tag = ul ? "ul" : "ol";
        if (list && list.tag !== tag) flushList();
        if (!list) list = { tag: tag, items: [] };
        list.items.push((ul || ol)[1]);
        return;
      }
      flushList();
      if (h) { flushPara(); out.push("<p><strong>" + inline(h[1]) + "</strong></p>"); return; }
      para.push(line);
    });
    flushPara();
    flushList();
    return out.join("");
  }
  function markdown(src) {
    var parts = src.split(/^```[^\n]*$/m);
    var html = "";
    for (var i = 0; i < parts.length; i++) {
      if (i % 2 === 1) html += "<pre><code>" + esc(parts[i].replace(/^\n/, "").replace(/\n$/, "")) + "</code></pre>";
      else html += blocks(parts[i]);
    }
    return html;
  }

  // ---- Rendering ----
  function el(tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text !== undefined) e.textContent = text;
    return e;
  }
  function turn(role) {
    var li = el("li", "turn turn--" + (role === "user" ? "user" : "kvaps"));
    var av = el("div", "turn__av");
    if (role === "user") {
      av.textContent = t("you_short");
    } else {
      var img = document.createElement("img");
      img.src = "/img/kvaps-avatar.jpg";
      img.width = 32;
      img.height = 32;
      img.alt = "";
      av.appendChild(img);
    }
    var body = el("div", "turn__body");
    body.appendChild(el("div", "turn__who", role === "user" ? t("you") : "kvaps"));
    li.appendChild(av);
    li.appendChild(body);
    log.appendChild(li);
    return body;
  }
  function renderUser(text) {
    var body = turn("user");
    body.appendChild(el("p", "turn__text", text));
  }
  function renderAnswer(question, status) {
    var body = turn("assistant");
    var prose = el("div", "prose");
    body.appendChild(prose);
    var st = el("p", "turn__status");
    body.appendChild(st);
    var view = {
      set: function (text, typing) {
        prose.innerHTML = markdown(text) || "";
        prose.classList.toggle("typing", !!typing);
        prose.hidden = !text && !typing;
      },
      status: function (msg, isError) {
        st.textContent = msg || "";
        st.hidden = !msg;
        st.classList.toggle("turn__status--error", !!isError);
      },
      finish: function (text, answerId) {
        view.set(text, false);
        window.Kaas.addCopyButtons(body);
        // Only answers the server recorded can be shared.
        if (text && answerId && window.KaasShare) body.appendChild(window.KaasShare.bar(window.KaasShare.forAnswer(question, answerId)));
      }
    };
    view.status(status);
    return view;
  }
  function scrollDown() {
    window.scrollTo({ top: document.body.scrollHeight, behavior: "smooth" });
  }

  function restore() {
    if (!history.length) return;
    intro.hidden = true;
    var lastQ = "";
    history.forEach(function (m) {
      if (m.role === "user") { lastQ = m.content; renderUser(m.content); }
      else renderAnswer(lastQ).finish(m.content, m.id);
    });
  }

  // ---- SSE over fetch ----
  function parseEvents(buffer, onEvent) {
    var idx;
    while ((idx = buffer.indexOf("\n\n")) >= 0) {
      var raw = buffer.slice(0, idx);
      buffer = buffer.slice(idx + 2);
      var ev = "message";
      var data = "";
      raw.split("\n").forEach(function (line) {
        if (line.indexOf("event:") === 0) ev = line.slice(6).trim();
        else if (line.indexOf("data:") === 0) data += line.slice(5).trim();
      });
      var payload = {};
      try { payload = data ? JSON.parse(data) : {}; } catch (e) { /* ignore */ }
      onEvent(ev, payload);
    }
    return buffer;
  }

  function ask(question) {
    if (busy) return;
    busy = true;
    send.disabled = true;
    intro.hidden = true;
    renderUser(question);
    history.push({ role: "user", content: question });
    save();
    var view = renderAnswer(question, "");
    view.set("", true);
    scrollDown();

    var answer = "";
    var answerId = "";
    var blocked = false;
    var failed = false;
    var frame = 0;
    function paint() {
      frame = 0;
      view.set(answer, true);
    }
    function onEvent(ev, p) {
      if (ev === "token" && p.t) {
        answer += p.t;
        view.status("");
        if (!frame) frame = requestAnimationFrame(paint);
      } else if (ev === "replace") {
        answer = p.t || "";
        if (!frame) frame = requestAnimationFrame(paint);
      } else if (ev === "done") {
        answerId = p.answer_id || "";
        blocked = !!p.blocked;
      } else if (ev === "queue") {
        view.status(p.message || t("queued"));
      } else if (ev === "error") {
        failed = true;
        view.status(p.message || t("error"), true);
      }
    }

    fetch("/api/chat", {
      method: "POST",
      headers: { "Content-Type": "application/json", Accept: "text/event-stream" },
      body: JSON.stringify({
        messages: history.slice(-8).map(function (m) { return { role: m.role, content: m.content }; }),
        lang: window.Kaas.lang
      })
    }).then(function (r) {
      var ct = r.headers.get("Content-Type") || "";
      if (!r.ok || ct.indexOf("text/event-stream") < 0) {
        return r.json().catch(function () { return {}; }).then(function (j) {
          failed = true;
          view.status(j.error || t("error_status", { status: r.status }), true);
        });
      }
      var reader = r.body.getReader();
      var dec = new TextDecoder();
      var buf = "";
      function pump() {
        return reader.read().then(function (res) {
          if (res.done) {
            parseEvents(buf + "\n\n", onEvent);
            return;
          }
          buf = parseEvents(buf + dec.decode(res.value, { stream: true }), onEvent);
          return pump();
        });
      }
      return pump();
    }).catch(function () {
      failed = true;
      view.status(t("error_conn"), true);
    }).then(function () {
      if (frame) cancelAnimationFrame(frame);
      if (answer && blocked) {
        // A refused turn stays on screen but not in the context sent back,
        // so one refusal does not poison the rest of the conversation.
        history.pop();
      } else if (answer) {
        var entry = { role: "assistant", content: answer };
        if (answerId) entry.id = answerId;
        history.push(entry);
      } else {
        history.pop(); // drop the unanswered question so it can be resent
        if (!failed) view.status(t("error_empty"), true);
      }
      save();
      view.finish(answer, answerId);
      busy = false;
      send.disabled = false;
      input.focus();
    });
  }

  form.addEventListener("submit", function (ev) {
    ev.preventDefault();
    var q = input.value.trim();
    if (!q) return;
    input.value = "";
    ask(q);
  });
  input.addEventListener("keydown", function (ev) {
    if (ev.key === "Enter" && !ev.shiftKey && !ev.isComposing) {
      ev.preventDefault();
      form.requestSubmit ? form.requestSubmit() : form.dispatchEvent(new Event("submit"));
    }
  });
  root.querySelectorAll("[data-q]").forEach(function (b) {
    b.addEventListener("click", function () { ask(b.dataset.q); });
  });
  var resetBtn = root.querySelector("[data-reset]");
  if (resetBtn) {
    resetBtn.addEventListener("click", function () {
      history = [];
      save();
      log.querySelectorAll(".turn").forEach(function (t) { t.remove(); });
      intro.hidden = false;
    });
  }

  restore();
})();
