// Tabs and copy buttons. Without script every panel shows in turn and nothing is lost.
(function () {
  // Tabs: [data-tabs] holds [role=tab] buttons whose aria-controls name their panels. Panels share
  // one grid cell once is-tabbed is set, so switching never changes the height around them.
  document.querySelectorAll("[data-tabs]").forEach(function (group) {
    var tabs = Array.prototype.slice.call(group.querySelectorAll('[role="tab"]'));
    if (!tabs.length) return;
    group.classList.add("is-tabbed");

    function select(tab, focus) {
      tabs.forEach(function (t) {
        var on = t === tab;
        var panel = document.getElementById(t.getAttribute("aria-controls"));
        t.setAttribute("aria-selected", on ? "true" : "false");
        t.tabIndex = on ? 0 : -1;
        if (panel) {
          panel.setAttribute("aria-hidden", on ? "false" : "true");
          if (on) panel.removeAttribute("inert");
          else panel.setAttribute("inert", "");
        }
      });
      if (focus) tab.focus();
    }

    tabs.forEach(function (tab, i) {
      tab.addEventListener("click", function () {
        select(tab, false);
      });
      tab.addEventListener("keydown", function (e) {
        var next = null;
        if (e.key === "ArrowRight") next = tabs[(i + 1) % tabs.length];
        else if (e.key === "ArrowLeft") next = tabs[(i - 1 + tabs.length) % tabs.length];
        else if (e.key === "Home") next = tabs[0];
        else if (e.key === "End") next = tabs[tabs.length - 1];
        if (next) {
          e.preventDefault();
          select(next, true);
        }
      });
    });
    select(tabs.filter(function (t) { return t.getAttribute("aria-selected") === "true"; })[0] || tabs[0], false);
  });

  // Copy: a text button, "Copy" then "Copied". data-copy holds the text, or data-copy-from names
  // the element whose text to copy.
  document.querySelectorAll("[data-copy], [data-copy-from]").forEach(function (button) {
    if (!navigator.clipboard) {
      button.hidden = true;
      return;
    }
    button.addEventListener("click", function () {
      var from = button.getAttribute("data-copy-from");
      var text = from ? (document.getElementById(from) || {}).textContent : button.getAttribute("data-copy");
      if (!text) return;
      navigator.clipboard.writeText(text.trim() + "\n").then(function () {
        button.textContent = "Copied";
        setTimeout(function () {
          button.textContent = "Copy";
        }, 1600);
      });
    });
  });
})();
