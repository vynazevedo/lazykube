package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestAllowedURIOnlyAcceptsTheInternalIndex(t *testing.T) {
	for uri, want := range map[string]bool{
		"wails://localhost/":                 true,
		"wails://localhost":                  true,
		"wails://localhost/index.html":       true,
		"wails://localhost/app.js":           false,
		"wails://localhost/?x=1":             false,
		"wails://localhost/#frag":            false,
		"wails://localhost:80/":              false,
		"wails://user@localhost/":            false,
		"wails://evil/":                      false,
		"https://localhost/":                 false,
		"http://127.0.0.1/":                  false,
		"file:///etc/passwd":                 false,
		"about:blank":                        false,
		"about:srcdoc":                       false,
		"data:text/html,<b>x</b>":            false,
		"javascript:alert(1)":                false,
		"blob:wails://localhost/abc":         false,
		"wails:localhost/":                   false,
		"WAILS://LOCALHOST/../../index.html": false,
		"":                                   false,
	} {
		if got := allowedURI(uri); got != want {
			t.Errorf("allowedURI(%q) = %v, want %v", uri, got, want)
		}
	}
}

func TestRuntimeCallAllowlist(t *testing.T) {
	info := `{"object":0,"method":0,"args":{"call-id":"a1","methodName":"github.com/vynazevedo/lazykube/internal/desktop.Facade.Info","args":[]}}`
	overview := `{"object":0,"method":0,"args":{"call-id":"a1","methodName":"github.com/vynazevedo/lazykube/internal/desktop.Facade.Overview"}}`
	for _, ok := range []string{info, overview} {
		if !allowedRuntimeCall([]byte(ok)) {
			t.Errorf("allowed call refused: %s", ok)
		}
	}
	for name, body := range map[string]string{
		"clipboard":         `{"object":1,"method":1,"args":{"text":"x"}}`,
		"application quit":  `{"object":2,"method":2,"args":{}}`,
		"events emit":       `{"object":3,"method":0,"args":{"name":"x"}}`,
		"dialog":            `{"object":5,"method":0,"args":{}}`,
		"window close":      `{"object":6,"method":0,"args":{}}`,
		"system":            `{"object":8,"method":0,"args":{}}`,
		"browser open":      `{"object":9,"method":0,"args":{"url":"https://example.com"}}`,
		"cancel":            `{"object":10,"method":0,"args":{"call-id":"a"}}`,
		"other method":      `{"object":0,"method":0,"args":{"call-id":"a","methodName":"main.Other.Write"}}`,
		"prefix only":       `{"object":0,"method":0,"args":{"call-id":"a","methodName":"github.com/vynazevedo/lazykube/internal/desktop.Facade."}}`,
		"by id":             `{"object":0,"method":0,"args":{"call-id":"a","methodID":12345}}`,
		"with args":         `{"object":0,"method":0,"args":{"call-id":"a","methodName":"github.com/vynazevedo/lazykube/internal/desktop.Facade.Info","args":[1]}}`,
		"no call id":        `{"object":0,"method":0,"args":{"methodName":"github.com/vynazevedo/lazykube/internal/desktop.Facade.Info"}}`,
		"long call id":      `{"object":0,"method":0,"args":{"call-id":"` + strings.Repeat("a", 65) + `","methodName":"github.com/vynazevedo/lazykube/internal/desktop.Facade.Info"}}`,
		"unknown field":     `{"object":0,"method":0,"args":{"call-id":"a","methodName":"github.com/vynazevedo/lazykube/internal/desktop.Facade.Info","x":1}}`,
		"unknown top field": `{"object":0,"method":0,"x":1,"args":{"call-id":"a","methodName":"github.com/vynazevedo/lazykube/internal/desktop.Facade.Info"}}`,
		"trailing value":    info + `{}`,
		"missing object":    `{"method":0,"args":{"call-id":"a","methodName":"github.com/vynazevedo/lazykube/internal/desktop.Facade.Info"}}`,
		"call method 1":     `{"object":0,"method":1,"args":{"call-id":"a","methodName":"github.com/vynazevedo/lazykube/internal/desktop.Facade.Info"}}`,
		"not json":          `object=0`,
		"empty":             ``,
	} {
		if allowedRuntimeCall([]byte(body)) {
			t.Errorf("%s accepted: %s", name, body)
		}
	}
}

func armed(t *testing.T) {
	t.Helper()
	guardReady.Store(true)
	t.Cleanup(func() { guardReady.Store(false) })
}

func serve(t *testing.T, method, target, body string, header map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	assets, err := fs.Sub(frontend, "frontend")
	if err != nil {
		t.Fatal(err)
	}
	reached := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		if req.URL.Path == runtimePath {
			rw.WriteHeader(http.StatusTeapot)
			return
		}
		application.BundledAssetFileServer(assets).ServeHTTP(rw, req)
	})
	req := httptest.NewRequest(method, "wails://localhost"+target, strings.NewReader(body))
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	guardMiddleware(reached).ServeHTTP(rec, req)
	if got := rec.Header().Get("Content-Security-Policy"); got != contentSecurityPolicy {
		t.Errorf("%s %s answered without the CSP: %q", method, target, got)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("%s %s answered without nosniff", method, target)
	}
	return rec
}

func TestNothingIsServedBeforeTheGuardIsConfirmed(t *testing.T) {
	info := `{"object":0,"method":0,"args":{"call-id":"a","methodName":"github.com/vynazevedo/lazykube/internal/desktop.Facade.Info"}}`
	for _, c := range []struct{ method, target, body string }{
		{"GET", "/", ""}, {"GET", "/index.html", ""}, {"GET", "/app.js", ""}, {"GET", "/app.css", ""},
		{"GET", runtimeJSPath, ""}, {"GET", "/fonts/Inter-Regular.woff2", ""}, {"POST", runtimePath, info},
	} {
		rec := serve(t, c.method, c.target, c.body, nil)
		if rec.Code != http.StatusServiceUnavailable || rec.Body.Len() > len(http.StatusText(http.StatusServiceUnavailable)) {
			t.Errorf("%s %s before the guard = %d %q", c.method, c.target, rec.Code, rec.Body.String())
		}
	}
	armed(t)
	if rec := serve(t, "GET", "/app.js", "", nil); rec.Code != http.StatusOK {
		t.Fatalf("after the guard app.js = %d", rec.Code)
	}
}

func TestServedHookSeesEveryRequestWithItsStatus(t *testing.T) {
	var got []string
	hook := func(p string, status int) { got = append(got, fmt.Sprintf("%s %d", p, status)) }
	servedRequest.Store(&hook)
	t.Cleanup(func() { servedRequest.Store(nil) })
	serve(t, "GET", "/app.js", "", nil)
	armed(t)
	serve(t, "GET", "/app.js", "", nil)
	serve(t, "GET", "/nada", "", nil)
	if want := []string{"/app.js 503", "/app.js 200", "/nada 404"}; !slices.Equal(got, want) {
		t.Fatalf("served %v, want %v", got, want)
	}
}

func TestMiddlewareServesOnlyTheAllowlist(t *testing.T) {
	armed(t)
	info := `{"object":0,"method":0,"args":{"call-id":"a","methodName":"github.com/vynazevedo/lazykube/internal/desktop.Facade.Info"}}`
	for _, c := range []struct {
		method, target, body string
		header               map[string]string
		want                 int
	}{
		{"GET", "/", "", nil, http.StatusOK},
		{"GET", "/index.html", "", nil, http.StatusOK},
		{"GET", "/app.js", "", nil, http.StatusOK},
		{"GET", "/app.css", "", nil, http.StatusOK},
		{"GET", "/fonts/Inter-Regular.woff2", "", nil, http.StatusOK},
		{"HEAD", "/app.css", "", nil, http.StatusOK},
		{"GET", "/fonts/FONTES.md", "", nil, http.StatusNotFound},
		{"GET", "/fonts/Inter-OFL.txt", "", nil, http.StatusNotFound},
		{"GET", "/fonts/", "", nil, http.StatusNotFound},
		{"GET", "/app.js?x=1", "", nil, http.StatusNotFound},
		{"GET", "/../main.go", "", nil, http.StatusNotFound},
		{"GET", "/nao-existe", "", nil, http.StatusNotFound},
		{"GET", "/wails/custom.js", "", nil, http.StatusNotFound},
		{"GET", "/wails/transport.js", "", nil, http.StatusNotFound},
		{"GET", "/wails/event-payload/1", "", nil, http.StatusNotFound},
		{"GET", "/wails/stream", "", nil, http.StatusNotFound},
		{"GET", "/wails/flags", "", nil, http.StatusNotFound},
		{"POST", "/index.html", "", nil, http.StatusMethodNotAllowed},
		{"PUT", "/app.js", "", nil, http.StatusMethodNotAllowed},
		{"GET", "/wails/runtime", "", nil, http.StatusForbidden},
		{"POST", "/wails/runtime?object=1&method=1", "", nil, http.StatusForbidden},
		{"POST", "/wails/runtime", `{"object":1,"method":1,"args":{}}`, nil, http.StatusForbidden},
		{"POST", "/wails/runtime", info, map[string]string{"x-wails-chunk-id": "c"}, http.StatusForbidden},
		{"POST", "/wails/runtime", strings.Repeat(" ", maxRuntimeBody) + info, nil, http.StatusForbidden},
		{"POST", "/wails/runtime", info, nil, http.StatusTeapot},
		{"POST", "//wails/./runtime", info, nil, http.StatusNotFound},
		{"POST", "/wails/%72untime", info, nil, http.StatusNotFound},
		{"GET", "/fonts/../app.js", "", nil, http.StatusNotFound},
	} {
		if rec := serve(t, c.method, c.target, c.body, c.header); rec.Code != c.want {
			t.Errorf("%s %s = %d, want %d", c.method, c.target, rec.Code, c.want)
		}
	}
}

func TestEveryEmbeddedWebFileIsAllowlistedAndViceVersa(t *testing.T) {
	var served []string
	err := fs.WalkDir(frontend, "frontend", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel := strings.TrimPrefix(p, "frontend")
		switch {
		case strings.HasSuffix(rel, ".txt"), strings.HasSuffix(rel, ".md"):
		default:
			served = append(served, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := slices.DeleteFunc(slices.Clone(assetPaths), func(p string) bool { return p == "/" || p == runtimeJSPath })
	slices.Sort(served)
	slices.Sort(want)
	if !slices.Equal(served, want) {
		t.Fatalf("embedded %v, allowlisted %v", served, want)
	}
}

func TestFrontendHasNoInlineCodeOrExternalReference(t *testing.T) {
	html, _ := frontend.ReadFile("frontend/index.html")
	js, _ := frontend.ReadFile("frontend/app.js")
	css, _ := frontend.ReadFile("frontend/app.css")
	scripts := regexp.MustCompile(`(?is)<script\b[^>]*>(.*?)</script>`).FindAllSubmatch(html, -1)
	if len(scripts) != 1 || strings.TrimSpace(string(scripts[0][1])) != "" || !strings.Contains(string(scripts[0][0]), `src="/app.js"`) {
		t.Errorf("index.html loads exactly one external module and no inline script: %q", scripts)
	}
	for name, re := range map[string]string{
		"inline style block": `(?i)<style\b`,
		"style attribute":    `(?i)\sstyle\s*=`,
		"event handler":      `(?i)\son[a-z]+\s*=`,
		"iframe or object":   `(?i)<(iframe|object|embed|frame|base|form)\b`,
		"javascript url":     `(?i)javascript:`,
		"external url":       `(?i)(https?:|wss?:|//[a-z0-9])`,
		"meta refresh":       `(?i)http-equiv`,
	} {
		if regexp.MustCompile(re).Match(html) {
			t.Errorf("index.html has %s", name)
		}
	}
	for name, re := range map[string]string{
		"eval":          `\beval\s*\(`,
		"new Function":  `new\s+Function`,
		"innerHTML":     `innerHTML|outerHTML|insertAdjacentHTML|document\.write`,
		"timer string":  `set(Timeout|Interval)\s*\(\s*["'\x60]`,
		"external url":  `(?i)(https?:|wss?:)`,
		"storage":       `localStorage|sessionStorage|indexedDB`,
		"other runtime": `Clipboard|Browser|Dialogs|Window|Events|Application`,
		"other import":  `import\s*\(`,
	} {
		if regexp.MustCompile(re).Match(js) {
			t.Errorf("app.js has %s", name)
		}
	}
	if regexp.MustCompile(`(?i)(https?:|@import|//[a-z0-9])`).Match(css) {
		t.Error("app.css references something outside the bundle")
	}
}

func TestEmbeddedFontsMatchTheRecordedChecksums(t *testing.T) {
	record, err := frontend.ReadFile("frontend/fonts/FONTES.md")
	if err != nil {
		t.Fatal(err)
	}
	row := regexp.MustCompile(`^\| ([A-Za-z-]+\.(?:woff2|txt)) \| [^|]+ \| [^|]+ \| ([0-9a-f]{64}) \|$`)
	seen := 0
	sc := bufio.NewScanner(strings.NewReader(string(record)))
	for sc.Scan() {
		m := row.FindStringSubmatch(sc.Text())
		if m == nil {
			continue
		}
		seen++
		b, err := frontend.ReadFile("frontend/fonts/" + m[1])
		if err != nil {
			t.Errorf("%s is recorded but not embedded", m[1])
			continue
		}
		if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != m[2] {
			t.Errorf("%s does not match the recorded sha256", m[1])
		}
	}
	entries, _ := fs.ReadDir(frontend, "frontend/fonts")
	if seen != 10 || len(entries) != 11 {
		t.Fatalf("10 recorded files plus FONTES.md, got %d rows and %d entries", seen, len(entries))
	}
}

func TestWailsIsPinnedToAnExactRelease(t *testing.T) {
	mod, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`(?m)^\s*github\.com/wailsapp/wails/v3 v3\.1\.0$`).Match(mod) {
		t.Fatal("wails must stay pinned to v3.1.0")
	}
	sum, err := os.ReadFile("go.sum")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sum), "github.com/wailsapp/wails/v3 v3.1.0 h1:ld0AXSicXiTTsIvmTq3qNn9FzCP8vIHRSJdkRLgaAo8=") {
		t.Fatal("go.sum lost the checksum of wails v3.1.0 published by sum.golang.org")
	}
}

func TestPermissionsAreAllDenied(t *testing.T) {
	perms := denyAll()
	if len(perms) != 5 {
		t.Fatalf("every permission type is listed: %v", perms)
	}
	for k, v := range perms {
		if v != application.PermissionDeny {
			t.Errorf("%v is not denied", k)
		}
	}
}

func TestNetworkBadgeClaimsOnlyWhatTheObserverProves(t *testing.T) {
	page, err := os.ReadFile("frontend/index.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page), `<span class="badge">não abre porta de rede</span>`) {
		t.Fatal("the network badge must say exactly what the observer proves: não abre porta de rede")
	}
	for _, claim := range []string{"sem porta de rede aberta", "sem rede", "nenhuma conexao", "offline"} {
		if strings.Contains(strings.ToLower(string(page)), claim) {
			t.Errorf("the page makes a network claim the observer does not prove: %q", claim)
		}
	}
}

func TestMessageGateLetsOneRuntimeReadyThroughPerCommittedDocument(t *testing.T) {
	var g messageGate
	if g.allow(runtimeReadyMessage) {
		t.Fatal("runtime:ready before any committed document must not reach Wails")
	}
	g.documentCommitted()
	if !g.allow(runtimeReadyMessage) {
		t.Fatal("the first runtime:ready of a committed document must reach Wails")
	}
	for _, m := range []string{runtimeReadyMessage, runtimeReadyMessage} {
		if g.allow(m) {
			t.Fatal("a repeated runtime:ready of the same document reached Wails")
		}
	}
	for _, m := range []string{"wails:drag", "wails:resize:se", "wails:non-client-region:{}", "nao-wails", ""} {
		if !g.allow(m) {
			t.Fatalf("%q is not a runtime:ready and keeps going to Wails", m)
		}
	}
	g.documentCommitted()
	if !g.allow(runtimeReadyMessage) {
		t.Fatal("a new committed document gets its own runtime:ready")
	}
}

func TestMessageGateConcurrentBurstPassesExactlyOne(t *testing.T) {
	var g messageGate
	g.documentCommitted()
	var passed atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if g.allow(runtimeReadyMessage) {
				passed.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if n := passed.Load(); n != 1 {
		t.Fatalf("a concurrent burst of runtime:ready let %d through, want exactly 1", n)
	}
}
