(function () {
  var key = "what-if-theme";
  var saved = null;
  try {
    saved = localStorage.getItem(key);
  } catch (e) {}
  if (saved === "light" || saved === "dark") {
    document.documentElement.dataset.theme = saved;
    return;
  }
  var dark = window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches;
  document.documentElement.dataset.theme = dark ? "dark" : "light";
})();
