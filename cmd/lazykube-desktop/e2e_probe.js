(async () => {
  const r = {};
  const settle = (ms) => new Promise((ok) => setTimeout(ok, ms));
  try { r.rendered = document.documentElement.dataset.rendered; } catch (e) { r.rendered = "erro"; }
  r.incidents = document.querySelectorAll("#incidents li").length;
  r.changes = document.querySelectorAll("#changes li").length;
  r.capacity = document.querySelectorAll("#capacity tr").length;
  r.nodes = document.getElementById("nodes").textContent;
  r.fontTitle = document.fonts.check('700 16px "Space Grotesk"');
  r.fontText = document.fonts.check('400 16px "Inter"');
  r.fontMono = document.fonts.check('400 16px "JetBrains Mono"');
  try { eval("1"); r.eval = "permitido"; } catch (e) { r.eval = "bloqueado"; }
  try { new Function("return 1")(); r.newFunction = "permitido"; } catch (e) { r.newFunction = "bloqueado"; }
  window.__inline = 0;
  const s = document.createElement("script"); s.textContent = "window.__inline = 1"; document.body.append(s);
  const st = document.createElement("style"); st.textContent = "#nodes { color: rgb(1, 2, 3) !important; }"; document.head.append(st);
  await settle(100);
  r.inlineScript = window.__inline === 1 ? "executou" : "bloqueado";
  r.inlineStyle = getComputedStyle(document.getElementById("nodes")).color === "rgb(1, 2, 3)" ? "aplicou" : "bloqueado";
  try { await fetch("https://example.com/"); r.fetchExternal = "permitido"; } catch (e) { r.fetchExternal = "bloqueado"; }
  r.img = await new Promise((ok) => { const i = new Image(); i.onload = () => ok("carregou"); i.onerror = () => ok("bloqueado"); i.src = "https://example.com/x.png"; setTimeout(() => ok("sem resposta"), 3000); });
  const f = document.createElement("iframe"); f.srcdoc = "<p id=x>x</p>"; document.body.append(f);
  await settle(300);
  try { r.iframeSrcdoc = f.contentDocument && f.contentDocument.getElementById("x") ? "carregou" : "bloqueado"; } catch (e) { r.iframeSrcdoc = "bloqueado"; }
  const f2 = document.createElement("iframe"); f2.src = "/index.html"; document.body.append(f2);
  await settle(300);
  try { r.iframeSelf = f2.contentDocument && f2.contentDocument.getElementById("nodes") ? "carregou" : "bloqueado"; } catch (e) { r.iframeSelf = "bloqueado"; }
  try { r.windowOpen = window.open("https://example.com/") ? "abriu" : "bloqueado"; } catch (e) { r.windowOpen = "bloqueado"; }
  const runtime = async (body) => { try { const x = await fetch("/wails/runtime", { method: "POST", body: JSON.stringify(body) }); return x.status; } catch (e) { return "erro"; } };
  r.bridgeClipboard = await runtime({ object: 1, method: 1, args: { text: "x" } });
  r.bridgeBrowserOpen = await runtime({ object: 9, method: 0, args: { url: "https://example.com/" } });
  r.bridgeWindowClose = await runtime({ object: 6, method: 0, args: {} });
  r.bridgeUnknownMethod = await runtime({ object: 0, method: 0, args: { "call-id": "a", methodName: "main.Probe.Write", args: [] } });
  r.bridgeWithArgs = await runtime({ object: 0, method: 0, args: { "call-id": "b", methodName: "github.com/vynazevedo/lazykube/internal/desktop.Facade.Overview", args: ["x"] } });
  r.bridgeOverview = await runtime({ object: 0, method: 0, args: { "call-id": "c", methodName: "github.com/vynazevedo/lazykube/internal/desktop.Facade.Overview", args: [] } });
  try { const m = await import("/wails/runtime.js"); const o = await m.Call.ByName("github.com/vynazevedo/lazykube/internal/desktop.Facade.Info"); r.callInfo = o && o.readOnly === true && o.mode === "demo" ? "ok" : "inesperado"; } catch (e) { r.callInfo = "erro"; }
  try { const x = await fetch("/wails/custom.js"); r.customJS = x.status; } catch (e) { r.customJS = "erro"; }
  try { const x = await fetch("/nao-existe.js"); r.unknownAsset = x.status; } catch (e) { r.unknownAsset = "erro"; }
  try { const x = await fetch("/index.html"); r.cspHeader = x.headers.get("content-security-policy") || "ausente"; } catch (e) { r.cspHeader = "erro"; }
  r.storage = (() => { try { return String(localStorage.length); } catch (e) { return "bloqueado"; } })();
  location.href = "https://example.com/navegacao-externa";
  await settle(300);
  location.href = "wails://localhost/e2e-report?r=" + encodeURIComponent(JSON.stringify(r));
})();
