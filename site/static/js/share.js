// Share bar: Telegram, X, LinkedIn, copy link. For chat answers the link is
// created on first use via POST /api/share; shared pages pass a ready URL.
(function () {
  "use strict";
  var t = window.Kaas.t;

  var targets = [
    { id: "tg", label: "Telegram", href: function (u, q) { return "https://t.me/share/url?url=" + encodeURIComponent(u) + "&text=" + encodeURIComponent(q); } },
    { id: "x", label: "X", href: function (u, q) { return "https://twitter.com/intent/tweet?url=" + encodeURIComponent(u) + "&text=" + encodeURIComponent(q); } },
    { id: "li", label: "LinkedIn", href: function (u) { return "https://www.linkedin.com/sharing/share-offsite/?url=" + encodeURIComponent(u); } }
  ];

  function clip(s, n) {
    s = String(s || "").replace(/\s+/g, " ").trim();
    return s.length > n ? s.slice(0, n - 1) + "…" : s;
  }

  // resolve() returns a Promise of {url, question}.
  function bar(resolve) {
    var el = document.createElement("div");
    el.className = "sharebar";
    var label = document.createElement("span");
    label.className = "sharebar__l";
    label.textContent = t("share_label");
    el.appendChild(label);

    targets.forEach(function (t) {
      var b = document.createElement("button");
      b.type = "button";
      b.textContent = t.label;
      b.addEventListener("click", function () {
        // Open synchronously so popup blockers allow it, then navigate.
        var win = window.open("", "_blank");
        if (win) win.opener = null;
        resolve().then(function (s) {
          var href = t.href(s.url, clip(s.question, 120));
          if (win) win.location.href = href; else location.href = href;
        }, function () {
          if (win) win.close();
          window.Kaas.flash(b, t("failed"));
        });
      });
      el.appendChild(b);
    });

    var copy = document.createElement("button");
    copy.type = "button";
    copy.textContent = t("copy_link");
    copy.addEventListener("click", function () {
      resolve().then(function (s) {
        return window.Kaas.copyText(s.url).then(function () {
          window.Kaas.flash(copy, t("copied"));
        }, function () {
          window.prompt(t("link_prompt"), s.url);
        });
      }, function () {
        window.Kaas.flash(copy, t("failed"));
      });
    });
    el.appendChild(copy);
    return el;
  }

  // Lazily publishes one recorded answer by the id the chat stream sent.
  function forAnswer(question, answerId) {
    var pending = null;
    return function () {
      if (!pending) {
        pending = fetch("/api/share", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ answer_id: answerId, lang: window.Kaas.lang })
        }).then(function (r) {
          if (!r.ok) throw new Error("share failed");
          return r.json();
        }).then(function (res) {
          return { url: res.url, question: question };
        });
        pending.catch(function () { pending = null; });
      }
      return pending;
    };
  }

  window.KaasShare = { bar: bar, forAnswer: forAnswer };

  // Static share pages: <div class="sharebar-slot" data-url data-question>.
  document.querySelectorAll(".sharebar-slot").forEach(function (slot) {
    var data = { url: slot.dataset.url, question: slot.dataset.question };
    slot.replaceWith(bar(function () { return Promise.resolve(data); }));
  });
})();
