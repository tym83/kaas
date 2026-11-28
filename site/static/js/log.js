// Slack-like log window: channel switcher, filters, search, URL state.
(function () {
  "use strict";

  function init(root) {
    var full = root.dataset.mode === "full";
    var msgs = Array.prototype.slice.call(root.querySelectorAll(".msg"));
    var days = Array.prototype.slice.call(root.querySelectorAll(".day"));
    var side = Array.prototype.slice.call(root.querySelectorAll(".slack__side button"));
    var chSel = root.querySelector(".slack__chsel select");
    var title = root.querySelector(".slack__title");
    var topic = root.querySelector(".slack__topic");
    var pane = root.querySelector(".slack__msgs");
    var empty = root.querySelector(".slack__empty");
    var search = root.querySelector('input[name="q"]');
    var chips = Array.prototype.slice.call(root.querySelectorAll(".chip"));
    var sel = {
      where: root.querySelector('select[name="where"]'),
      period: root.querySelector('select[name="period"]'),
      result: root.querySelector('select[name="result"]')
    };
    var reset = root.querySelector(".slack__reset");

    var state = { ch: "", q: "", cat: [], where: "", period: "", result: "" };

    // Unread markers, Slack-style: per-channel "last seen" timestamps live in
    // this browser only. A first visit treats the last 24 hours as unread.
    var SEEN_KEY = "kvaps.log.seen.v1";
    var seen = null;
    try { seen = JSON.parse(localStorage.getItem(SEEN_KEY) || "null"); } catch (e) { seen = null; }
    if (!seen || typeof seen !== "object") seen = { _base: Date.now() / 1000 - 86400 };
    function lastSeen(ch) { return seen[ch] || seen._base || 0; }
    // Entries can be timestamped slightly ahead of the viewer's clock, so
    // "read" means "up to the newest message", not "up to now".
    var newestTs = msgs.reduce(function (acc, m) { return Math.max(acc, Number(m.dataset.ts) || 0); }, 0);
    function markSeen(ch) {
      var now = Math.max(Date.now() / 1000, newestTs);
      if (ch) { seen[ch] = now; } else { seen = { _base: now }; }
      try { localStorage.setItem(SEEN_KEY, JSON.stringify(seen)); } catch (e) { /* storage unavailable */ }
    }

    if (full) {
      var p = new URLSearchParams(location.search);
      state.ch = p.get("ch") || "";
      state.q = p.get("q") || "";
      state.cat = (p.get("cat") || "").split(",").filter(Boolean);
      state.where = p.get("where") || "";
      state.period = p.get("period") || "";
      state.result = p.get("result") || "";
    }

    function syncControls() {
      if (search) search.value = state.q;
      chips.forEach(function (c) {
        c.setAttribute("aria-pressed", state.cat.indexOf(c.dataset.cat) >= 0 ? "true" : "false");
      });
      Object.keys(sel).forEach(function (k) { if (sel[k]) sel[k].value = state[k]; });
      if (chSel) chSel.value = state.ch;
    }

    function writeURL() {
      if (!full) return;
      var p = new URLSearchParams();
      if (state.ch) p.set("ch", state.ch);
      if (state.q) p.set("q", state.q);
      if (state.cat.length) p.set("cat", state.cat.join(","));
      ["where", "period", "result"].forEach(function (k) { if (state[k]) p.set(k, state[k]); });
      var qs = p.toString();
      history.replaceState(null, "", location.pathname + (qs ? "?" + qs : "") + location.hash);
    }

    function matches(m, now) {
      var d = m.dataset;
      if (state.cat.length && state.cat.indexOf(d.cat) < 0) return false;
      if (state.where && d.where !== state.where) return false;
      if (state.result && d.result !== state.result) return false;
      if (state.period && Number(d.ts) < now - Number(state.period) * 86400) return false;
      if (state.q) {
        var words = state.q.toLowerCase().split(/\s+/).filter(Boolean);
        for (var i = 0; i < words.length; i++) {
          if (d.text.indexOf(words[i]) < 0) return false;
        }
      }
      return true;
    }

    function apply(scroll) {
      var now = Date.now() / 1000;
      markSeen(state.ch);
      var counts = { "": 0 };
      var shown = 0;
      msgs.forEach(function (m) {
        var ok = matches(m, now);
        if (ok && Number(m.dataset.ts) > lastSeen(m.dataset.ch)) {
          counts[""]++;
          counts[m.dataset.ch] = (counts[m.dataset.ch] || 0) + 1;
        }
        var visible = ok && (!state.ch || m.dataset.ch === state.ch);
        m.hidden = !visible;
        if (visible) shown++;
      });
      days.forEach(function (day) {
        day.hidden = !day.querySelector(".msg:not([hidden])");
      });
      side.forEach(function (b) {
        var n = counts[b.dataset.ch] || 0;
        var cnt = b.querySelector(".cnt");
        cnt.textContent = n;
        cnt.hidden = !n;
        b.classList.toggle("has-items", n > 0);
        b.classList.toggle("is-unread", n > 0);
        var active = b.dataset.ch === state.ch;
        b.classList.toggle("is-active", active);
        if (active) b.setAttribute("aria-current", "true"); else b.removeAttribute("aria-current");
      });
      var btn = side.filter(function (b) { return b.dataset.ch === state.ch; })[0];
      title.textContent = state.ch ? "# " + state.ch : root.dataset.allTitle;
      topic.textContent = state.ch ? (btn && btn.dataset.topic) || "" : root.dataset.allTopic;
      if (empty) empty.hidden = shown > 0 || msgs.length === 0;
      syncControls();
      writeURL();
      if (scroll) pane.scrollTop = pane.scrollHeight;
    }

    function setChannel(ch) {
      state.ch = ch;
      apply(true);
    }

    side.forEach(function (b) {
      b.addEventListener("click", function () { setChannel(b.dataset.ch); });
    });
    if (chSel) chSel.addEventListener("change", function () { setChannel(chSel.value); });
    if (search) {
      var t;
      search.addEventListener("input", function () {
        clearTimeout(t);
        t = setTimeout(function () { state.q = search.value.trim(); apply(true); }, 120);
      });
    }
    chips.forEach(function (c) {
      c.addEventListener("click", function () {
        var i = state.cat.indexOf(c.dataset.cat);
        if (i >= 0) state.cat.splice(i, 1); else state.cat.push(c.dataset.cat);
        apply(true);
      });
    });
    Object.keys(sel).forEach(function (k) {
      if (sel[k]) sel[k].addEventListener("change", function () { state[k] = sel[k].value; apply(true); });
    });
    if (reset) {
      reset.addEventListener("click", function () {
        state = { ch: state.ch, q: "", cat: [], where: "", period: "", result: "" };
        apply(true);
      });
    }

    apply(!location.hash);
    if (location.hash) {
      var target = document.getElementById(location.hash.slice(1));
      if (target && root.contains(target)) {
        target.hidden = false;
        var day = target.closest(".day");
        if (day) day.hidden = false;
        pane.scrollTop = target.offsetTop - pane.offsetTop - 40;
      }
    }
  }

  document.querySelectorAll(".slack").forEach(init);
})();
