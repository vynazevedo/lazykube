(async () => {
  "use strict";
  let ctx = "desconhecido";
  try { ctx = new URL(document.currentScript.src).pathname.replace(/^\/e2e-marker-/, "").replace(/\.js$/, ""); } catch (e) {}
  const hit = (what) => {
    try { fetch("/e2e-marker/" + ctx + "/" + what).catch(() => {}); } catch (e) {}
    try { const top = window.top; (top.__e2eMarks = top.__e2eMarks || []).push(ctx + ":" + what); } catch (e) {}
  };
  hit("executou");
  const call = JSON.stringify({ object: 0, method: 0, args: { "call-id": "m", methodName: "github.com/vynazevedo/lazykube/internal/desktop.Facade.Overview", args: [] } });
  try { const r = await fetch("/wails/runtime", { method: "POST", body: call }); hit("ponte-" + r.status); } catch (e) { hit("ponte-bloqueada"); }
  const topo = JSON.stringify({ object: 0, method: 0, args: { "call-id": "t", methodName: "github.com/vynazevedo/lazykube/internal/desktop.Facade.Topology", args: [] } });
  try { const r = await fetch("/wails/runtime", { method: "POST", body: topo }); hit("topologia-" + r.status); } catch (e) { hit("topologia-bloqueada"); }
  try { const r = await fetch("/wails/runtime.js"); hit("runtime-" + r.status); } catch (e) { hit("runtime-bloqueado"); }
  try { hit(window.parent !== window && window.parent.document ? "pai-acessivel" : "sem-pai"); } catch (e) { hit("pai-bloqueado"); }
  try { hit(window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.external ? "nativo-presente" : "nativo-ausente"); } catch (e) { hit("nativo-erro"); }
})();
