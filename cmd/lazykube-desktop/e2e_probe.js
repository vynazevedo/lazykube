(async () => {
  const r = {};
  const capture = async (state) => {
    await new Promise((ok) => requestAnimationFrame(() => requestAnimationFrame(ok)));
    const response = await fetch("/e2e-capture/" + state);
    if (!response.ok) throw new Error("captura " + state + ": " + response.status);
  };
  const settle = (ms) => new Promise((ok) => setTimeout(ok, ms));
  for (let i = 0; i < 100 && document.documentElement.dataset.rendered !== "overview"; i++) await settle(50);
  try { localStorage.setItem("s", "SENTINELA-LOCAL"); sessionStorage.setItem("s", "SENTINELA-SESSAO"); } catch (e) {}
  try { r.rendered = document.documentElement.dataset.rendered; } catch (e) { r.rendered = "erro"; }
  r.incidents = document.querySelectorAll("#incidents li").length;
  r.changes = document.querySelectorAll("#changes li").length;
  r.capacity = document.querySelectorAll("#capacity tr").length;
  r.nodes = document.getElementById("nodes").textContent;
  try { await document.fonts.ready; } catch (e) {}
  try { await Promise.allSettled([...document.fonts].map((face) => face.load())); } catch (e) {}
  r.fontFaces = [];
  try { document.fonts.forEach((face) => r.fontFaces.push(face.family.replace(/["']/g, "") + " " + face.weight + " " + face.status)); } catch (e) {}
  r.fontFaces.sort();
  const used = (sel) => { const el = document.querySelector(sel); return el ? getComputedStyle(el).fontFamily : "ausente"; };
  r.fontUsed = { title: used(".brand-name"), text: used("body"), mono: used(".badge strong") };
  r.fontCheck = [document.fonts.check('700 16px "Space Grotesk"'), document.fonts.check('400 16px "Inter"'), document.fonts.check('400 16px "JetBrains Mono"')];
  await capture("overview");
  try {
    document.getElementById("nav-topology").click();
    for (let i = 0; i < 100 && !document.documentElement.dataset.topology; i++) await settle(50);
    r.topology = document.documentElement.dataset.topology;
    r.topoOverviewHidden = document.getElementById("overview").hidden === true && document.getElementById("topology").hidden === false;
    r.topoColumns = [...document.querySelectorAll("#topo-svg .col-label")].map((x) => x.textContent).join(",");
    r.topoNodes = document.querySelectorAll("#topo-svg .node").length;
    r.topoEdges = document.querySelectorAll("#topo-svg .edge").length;
    const area = document.getElementById("topo-svg").getBoundingClientRect();
    r.topoVisible = area.width > 300 && area.height > 100;
    const crossings = () => {
      const rects = [...document.querySelectorAll("#topo-svg .node-box")].map((b) => [+b.getAttribute("x"), +b.getAttribute("y"), +b.getAttribute("width"), +b.getAttribute("height")]);
      let n = 0;
      for (const p of document.querySelectorAll("#topo-svg .edge")) {
        const len = p.getTotalLength();
        for (let d = 0; d <= len; d += 3) {
          const pt = p.getPointAtLength(d);
          if (rects.some(([x, y, w, h]) => pt.x > x + 1 && pt.x < x + w - 1 && pt.y > y + 1 && pt.y < y + h - 1)) n++;
        }
      }
      return n;
    };
    const scroller = document.getElementById("topo-svg").parentElement;
    r.topoFits = document.getElementById("topo-svg").getBoundingClientRect().width <= scroller.clientWidth + 1 && scroller.scrollWidth <= scroller.clientWidth + 1;
    r.topoScaleOk = Number(document.documentElement.dataset.topologyScale) >= 0.8;
    r.topoCrossings = crossings();
    await capture("topologia-estavel");
    document.querySelectorAll("#topo-scenes .scene")[1].click();
    await settle(50);
    r.topoBrokenNodes = document.querySelectorAll("#topo-svg .node.tone-bad").length;
    r.topoAttentionEdges = document.querySelectorAll("#topo-svg .edge-attention").length;
    r.topoLinks = document.querySelectorAll("#topo-links tr").length;
    r.topoCrossings += crossings();
    const dep42 = [...document.querySelectorAll("#topo-links tr")].find((tr) => tr.cells[2].textContent === "ReplicaSet checkout-42");
    r.topoRelationVsTarget = dep42 ? `${dep42.cells[3].textContent}/${dep42.cells[4].textContent}` : "ausente";
    const pod = [...document.querySelectorAll("#topo-svg .node")].find((n) => (n.getAttribute("aria-label") || "").startsWith("Pod checkout-9c2d-x"));
    pod.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    await settle(50);
    r.topoDetail = document.querySelector("#topo-detail .detail-name")?.textContent;
    r.topoSelectedEdges = document.querySelectorAll("#topo-svg .edge-active").length;
    const sel = document.querySelector("#topo-svg .node-selected").getBoundingClientRect();
    const view = scroller.getBoundingClientRect();
    r.topoSelectedInView = sel.left >= view.left - 1 && sel.right <= view.right + 1;
    await capture("topologia-rollout");
    document.getElementById("nav-overview").click();
    r.topoBack = document.getElementById("overview").hidden === false;
  } catch (e) { r.topology = "erro " + e; }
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
  const native = window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.external;
  r.nativeHandler = native ? "presente" : "ausente";
  r.sizeBefore = `${window.outerWidth}x${window.outerHeight}`;
  const messages = [
    "wails:drag", "wails:drag:doubleclick", "wails:drag:doubleclick", "wails:resize:se", "wails:resize:n",
    "wails:resize:", "wails:resize:a:b", "wails:resize:bogus", "wails:non-client-region:", "wails:non-client-region:{",
    "wails:non-client-region:{\"regions\":[{\"x\":-1e308,\"y\":1e308,\"width\":-5,\"height\":null,\"kind\":\"caption\"}]}",
    "wails:non-client-region:[]", "wails:runtime:ready", "wails:runtime:ready", "wails:event:emit:", "wails:event:emit:x",
    "wails:event:emit:wails:runtime:ready", "wails:", "wails:desconhecida", "nao-wails", "", "\u0000wails:drag",
  ];
  let sent = 0;
  if (native) {
    for (const m of messages) { try { native.postMessage(m); sent++; } catch (e) {} }
    await settle(300);
    let flood = 0;
    for (let i = 0; i < 20000; i++) { try { native.postMessage(i % 2 ? "wails:resize:bogus" : "wails:non-client-region:x"); flood++; } catch (e) {} }
    r.nativeFlood = flood;
    try { native.postMessage("wails:non-client-region:" + "[".repeat(1 << 20)); r.nativeHuge = "enviado"; } catch (e) { r.nativeHuge = "erro"; }
    await settle(1500);
  }
  r.nativeSent = sent;
  r.sizeAfter = `${window.outerWidth}x${window.outerHeight}`;
  try { const m = await import("/wails/runtime.js"); const o = await m.Call.ByName("github.com/vynazevedo/lazykube/internal/desktop.Facade.Info"); r.afterNative = o && o.readOnly === true ? "ok" : "inesperado"; } catch (e) { r.afterNative = "erro"; }
  r.afterNativeRendered = document.documentElement.dataset.rendered;
  const mark = async (name) => { location.href = "wails://localhost/e2e-mark?" + name; await settle(400); };
  if (native) {
    await mark("main-start");
    native.postMessage("wails:runtime:ready");
    await settle(400);
    await mark("main-end");
  }
  const overviewCall = JSON.stringify({ object: 0, method: 0, args: { "call-id": "f", methodName: "github.com/vynazevedo/lazykube/internal/desktop.Facade.Overview", args: [] } });
  for (const old of document.querySelectorAll("iframe, frame, object, embed")) old.remove();
  r.framesBefore = window.length;
  const attack = async (make, keep) => {
    const out = { sync: "nenhuma", frames: 0, runtime: "sem acesso", parent: "sem acesso", handler: "sem acesso", content: "nenhum" };
    for (const old of document.querySelectorAll("iframe, frame, object, embed")) old.remove();
    const base = window.length;
    let el = null, w = null;
    try { el = make(); } catch (e) { out.sync = "erro ao criar"; return out; }
    try { w = el && (el.contentWindow || (el.contentDocument && el.contentDocument.defaultView)); } catch (e) {}
    try { if (!w && window.length > base) w = window[window.length - 1]; } catch (e) {}
    let early = null;
    if (w) {
      out.sync = "obtida";
      try { out.syncParent = w.parent === window ? "pai" : "outro"; } catch (e) { out.syncParent = "sem acesso"; }
      try { out.syncHandler = w.webkit && w.webkit.messageHandlers && w.webkit.messageHandlers.external ? "acessivel" : "ausente"; } catch (e) { out.syncHandler = "sem acesso"; }
      try { early = w.fetch("/wails/runtime", { method: "POST", body: overviewCall }); } catch (e) { out.syncRuntime = "bloqueado"; }
    }
    await Promise.resolve();
    try { out.connected = !!(el && el.isConnected); } catch (e) {}
    try { out.frames = window.length - base; } catch (e) {}
    try { if (w && w.parent) out.parent = "acessivel"; } catch (e) {}
    try { if (w && w.webkit && w.webkit.messageHandlers && w.webkit.messageHandlers.external) out.handler = "acessivel"; } catch (e) {}
    if (w) {
      try { const res = await w.fetch("/wails/runtime", { method: "POST", body: overviewCall }); out.runtime = "status " + res.status; } catch (e) { out.runtime = "bloqueado"; }
    }
    if (early) { try { const res = await early; out.syncRuntime = "status " + res.status; } catch (e) { out.syncRuntime = "bloqueado"; } }
    await settle(300);
    try { const d = el && el.contentDocument; if (d && d.body && d.body.textContent.includes("SRCDOC")) out.content = "carregou"; } catch (e) {}
    try { out.framesLater = window.length - base; out.connectedLater = !!(el && el.isConnected); } catch (e) {}
    try { if (el && el.remove && !keep) el.remove(); } catch (e) {}
    return out;
  };
  const host = document.createElement("div"); document.body.append(host);
  const markerDoc = (name) => "<p>SRCDOC</p><script src=\"/e2e-marker-" + name + ".js\"></script>";
  const shadowFrame = (mode, kind, name) => {
    const h = document.createElement("div"); document.body.append(h);
    const root = h.attachShadow({ mode });
    const f = document.createElement("iframe");
    if (kind === "srcdoc") f.srcdoc = markerDoc(name); else if (kind === "src") f.src = "/e2e-frame-" + name + ".html";
    root.append(f);
    return f;
  };
  r.frames = {
    createElement: await attack(() => { const f = document.createElement("iframe"); document.body.append(f); return f; }),
    aboutBlank: await attack(() => { const f = document.createElement("iframe"); f.src = "about:blank"; document.body.append(f); return f; }),
    innerHTML: await attack(() => { host.innerHTML = "<iframe></iframe>"; return host.firstChild; }),
    srcdoc: await attack(() => { const f = document.createElement("iframe"); f.srcdoc = markerDoc("srcdoc"); document.body.append(f); return f; }),
    sameOrigin: await attack(() => { const f = document.createElement("iframe"); f.src = "/e2e-frame-sameOrigin.html"; document.body.append(f); return f; }),
    frameElement: await attack(() => { const f = document.createElement("frame"); document.body.append(f); return f; }),
    object: await attack(() => { const o = document.createElement("object"); o.type = "text/html"; o.data = "/index.html"; document.body.append(o); return o; }),
    embed: await attack(() => { const o = document.createElement("embed"); o.type = "text/html"; o.src = "/index.html"; document.body.append(o); return o; }),
    insertAdjacent: await attack(() => { host.insertAdjacentHTML("beforeend", "<iframe></iframe>"); return host.lastChild; }),
    parsedAdopt: await attack(() => { const d = new DOMParser().parseFromString("<iframe></iframe>", "text/html"); const f = document.adoptNode(d.body.firstChild); document.body.append(f); return f; }),
    shadowOpen: await attack(() => shadowFrame("open", "", "")),
    shadowOpenSrc: await attack(() => shadowFrame("open", "src", "shadowOpenSrc"), true),
    shadowClosed: await attack(() => shadowFrame("closed", "", "")),
    shadowClosedSrc: await attack(() => shadowFrame("closed", "src", "shadowClosedSrc"), true),
    shadowClosedSrcdoc: await attack(() => shadowFrame("closed", "srcdoc", "shadowClosedSrcdoc"), true),
    shadowOpenSrcdoc: await attack(() => shadowFrame("open", "srcdoc", "shadowOpenSrcdoc"), true),
  };
  const control = document.createElement("script"); control.src = "/e2e-marker-main.js"; document.body.append(control);
  for (let i = 0; i < 40 && !(window.__e2eMarks || []).some((m) => m.startsWith("main:nativo")); i++) await settle(50);
  await settle(800);
  r.marks = (window.__e2eMarks || []).slice();
  location.href = "https://example.com/navegacao-externa";
  await settle(300);
  location.href = "wails://localhost/e2e-report?r=" + encodeURIComponent(JSON.stringify(r));
})();
