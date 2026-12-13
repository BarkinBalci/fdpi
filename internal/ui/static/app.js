"use strict";

// Runs after htmx loads and before it starts: keep it within the page's
// strict content security policy.
htmx.config.allowEval = false;
htmx.config.allowScriptTags = false;
htmx.config.includeIndicatorStyles = false;
htmx.config.historyCacheSize = 0;

// fdpi stopped (or was uninstalled): say so instead of failing silently.
document.addEventListener("htmx:sendError", () => {
  const main = document.createElement("main");
  main.className = "message";
  const p = document.createElement("p");
  p.textContent = "fdpi isn't running.";
  main.append(p);
  document.body.replaceChildren(main);
});

// After Quit or Uninstall the page is replaced by a short message: close
// the window a moment later.
document.addEventListener("htmx:afterSwap", (e) => {
  if (e.detail.target === document.body) {
    setTimeout(() => window.close(), 1500);
  }
});
