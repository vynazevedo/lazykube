(function () {
  "use strict";
  const selector = "iframe, frame, object, embed, portal, fencedframe";
  if (window !== window.top) {
    try { if (window.frameElement) window.frameElement.remove(); } catch (e) {}
    try { window.stop(); } catch (e) {}
    return;
  }
  const purge = (root) => {
    if (!root || root.nodeType !== 1) return;
    if (root.matches(selector)) { root.remove(); return; }
    for (const el of root.querySelectorAll(selector)) el.remove();
  };
  new MutationObserver((records) => {
    for (const rec of records) for (const node of rec.addedNodes) purge(node);
  }).observe(document, { childList: true, subtree: true });
  purge(document.documentElement);
})();
