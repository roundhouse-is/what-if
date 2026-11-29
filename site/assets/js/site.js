(function () {
  var key = "what-if-theme";
  var root = document.documentElement;
  var toggle = document.getElementById("theme-toggle");

  function syncToggleLabel() {
    if (!toggle) return;
    var current = root.dataset.theme === "dark" ? "dark" : "light";
    toggle.textContent = current === "dark" ? "Theme: Dark" : "Theme: Light";
    toggle.setAttribute("aria-pressed", current === "dark" ? "true" : "false");
  }

  if (toggle) {
    syncToggleLabel();
    toggle.addEventListener("click", function () {
      var next = root.dataset.theme === "dark" ? "light" : "dark";
      root.dataset.theme = next;
      try {
        localStorage.setItem(key, next);
      } catch (e) {}
      syncToggleLabel();
    });
  }

  document.querySelectorAll("[data-tabgroup]").forEach(function (group) {
    var buttons = group.querySelectorAll(".tab-btn");
    var panes = group.querySelectorAll(".tab-pane");

    buttons.forEach(function (btn) {
      btn.addEventListener("click", function () {
        var target = btn.getAttribute("data-tab");
        buttons.forEach(function (b) {
          b.setAttribute("aria-selected", b === btn ? "true" : "false");
        });
        panes.forEach(function (pane) {
          pane.setAttribute("data-active", pane.getAttribute("data-panel") === target ? "true" : "false");
        });
      });
    });

    var copyBtn = group.querySelector(".copy-btn");
    if (copyBtn) {
      copyBtn.addEventListener("click", function () {
        var active = group.querySelector('.tab-pane[data-active="true"] pre');
        if (!active || !navigator.clipboard) return;
        navigator.clipboard.writeText(active.textContent || "").then(function () {
          var prev = copyBtn.textContent;
          copyBtn.textContent = "Copied";
          setTimeout(function () {
            copyBtn.textContent = prev;
          }, 1400);
        });
      });
    }
  });
})();
