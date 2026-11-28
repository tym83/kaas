// Theme toggle, copy buttons and UI strings. No dependencies.
(function () {
  "use strict";

  // UI strings in the page language, emitted by the page as
  // <script id="kaas-i18n" type="application/json">. Unknown keys return
  // the key itself so a missing string is visible, not blank.
  var strings = {};
  try {
    var src = document.getElementById("kaas-i18n");
    if (src) strings = JSON.parse(src.textContent) || {};
  } catch (e) {
    strings = {};
  }
  function t(key, vars) {
    var s = Object.prototype.hasOwnProperty.call(strings, key) ? strings[key] : key;
    if (vars) s = s.replace(/\{(\w+)\}/g, function (m, k) { return k in vars ? vars[k] : m; });
    return s;
  }
  // Page language for API requests: "ru" or "en".
  var lang = (document.documentElement.lang || "ru").toLowerCase().split("-")[0];

  function store(key, value) {
    try {
      if (value === undefined) return localStorage.getItem(key);
      localStorage.setItem(key, value);
    } catch (e) {
      return null;
    }
    return null;
  }

  function currentTheme() {
    var t = document.documentElement.dataset.theme;
    if (t === "dark" || t === "light") return t;
    return window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
  }

  var toggle = document.querySelector(".theme");
  if (toggle) {
    toggle.addEventListener("click", function () {
      var next = currentTheme() === "dark" ? "light" : "dark";
      document.documentElement.dataset.theme = next;
      store("theme", next);
    });
  }

  function copyText(text) {
    if (navigator.clipboard && window.isSecureContext) {
      return navigator.clipboard.writeText(text);
    }
    return new Promise(function (resolve, reject) {
      var ta = document.createElement("textarea");
      ta.value = text;
      ta.setAttribute("readonly", "");
      ta.style.position = "fixed";
      ta.style.opacity = "0";
      document.body.appendChild(ta);
      ta.select();
      try {
        document.execCommand("copy") ? resolve() : reject(new Error("copy failed"));
      } catch (e) {
        reject(e);
      } finally {
        document.body.removeChild(ta);
      }
    });
  }

  function flash(btn, text) {
    var old = btn.dataset.label || btn.textContent;
    btn.dataset.label = old;
    btn.textContent = text;
    setTimeout(function () { btn.textContent = old; }, 1400);
  }

  // Copy buttons on code blocks in prose and snippets.
  function addCopyButtons(root) {
    root.querySelectorAll(".snippet pre, .prose pre").forEach(function (pre) {
      if (pre.parentNode.classList.contains("copy-wrap")) return;
      var wrap = document.createElement("div");
      wrap.className = "copy-wrap";
      pre.parentNode.insertBefore(wrap, pre);
      wrap.appendChild(pre);
      var btn = document.createElement("button");
      btn.type = "button";
      btn.className = "copy";
      btn.textContent = t("copy");
      btn.addEventListener("click", function () {
        copyText(pre.innerText.replace(/\n$/, "")).then(
          function () { flash(btn, t("copied")); },
          function () { flash(btn, t("failed")); }
        );
      });
      wrap.appendChild(btn);
    });
  }

  // [data-copy] buttons copy their attribute value.
  document.addEventListener("click", function (ev) {
    var btn = ev.target.closest && ev.target.closest("[data-copy]");
    if (!btn) return;
    copyText(btn.getAttribute("data-copy")).then(
      function () { flash(btn, t("copied")); },
      function () { flash(btn, t("failed")); }
    );
  });

  addCopyButtons(document);
  window.Kaas = { copyText: copyText, flash: flash, addCopyButtons: addCopyButtons, store: store, t: t, lang: lang };
})();
