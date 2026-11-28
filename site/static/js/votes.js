// Idea votes: one per visitor per idea, enforced by the server.
(function () {
  "use strict";
  var t = window.Kaas.t;
  var buttons = Array.prototype.slice.call(document.querySelectorAll(".vote[data-slug]"));
  if (!buttons.length) return;

  function voted(slug, set) {
    var key = "voted:" + slug;
    try {
      if (set) localStorage.setItem(key, "1");
      return localStorage.getItem(key) === "1";
    } catch (e) {
      return false;
    }
  }

  function render(btn, n, isVoted) {
    btn.querySelector(".vote__n").textContent = n;
    if (isVoted) {
      btn.setAttribute("aria-pressed", "true");
      btn.querySelector(".vote__l").textContent = t("vote_done");
    }
  }

  fetch("/api/votes", { headers: { Accept: "application/json" } })
    .then(function (r) { return r.ok ? r.json() : {}; })
    .catch(function () { return {}; })
    .then(function (counts) {
      buttons.forEach(function (b) {
        render(b, counts[b.dataset.slug] || 0, voted(b.dataset.slug));
      });
    });

  buttons.forEach(function (b) {
    b.addEventListener("click", function () {
      if (b.getAttribute("aria-pressed") === "true") return;
      b.disabled = true;
      fetch("/api/vote/" + encodeURIComponent(b.dataset.slug), { method: "POST" })
        .then(function (r) {
          if (!r.ok) throw new Error("vote failed");
          return r.json();
        })
        .then(function (res) {
          voted(b.dataset.slug, true);
          buttons.forEach(function (other) {
            if (other.dataset.slug === b.dataset.slug) render(other, res.votes, true);
          });
        })
        .catch(function () {
          b.querySelector(".vote__l").textContent = t("vote_retry");
        })
        .then(function () { b.disabled = false; });
    });
  });
})();
