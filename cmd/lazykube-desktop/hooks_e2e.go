//go:build e2e && linux && cgo && gtk3

package main

import (
	_ "embed"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const e2eOptIn = "LAZYKUBE_DESKTOP_E2E"

//go:embed e2e_probe.js
var probeJS string

//go:embed e2e_marker.js
var markerJS string

var markerContexts = []string{"main", "srcdoc", "sameOrigin", "shadowOpenSrc", "shadowClosedSrc", "shadowOpenSrcdoc", "shadowClosedSrcdoc"}

func testAssets(next http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		if !guardReady.Load() || req.Method != http.MethodGet || req.URL.RawQuery != "" {
			next.ServeHTTP(rw, req)
			return
		}
		if state, ok := strings.CutPrefix(req.URL.Path, "/e2e-capture/"); ok {
			switch state {
			case "overview", "topologia-estavel", "topologia-rollout":
			default:
				http.NotFound(rw, req)
				return
			}
			if dir := os.Getenv("LAZYKUBE_E2E_CAPTURE_ACK"); dir != "" {
				e2eLog("E2E-CAPTURE %s", state)
				deadline := time.Now().Add(30 * time.Second)
				for {
					if _, err := os.Stat(filepath.Join(dir, state)); err == nil {
						break
					}
					if time.Now().After(deadline) {
						http.Error(rw, "captura nao concluida", http.StatusGatewayTimeout)
						return
					}
					time.Sleep(25 * time.Millisecond)
				}
			}
			securityHeaders(rw.Header())
			rw.WriteHeader(http.StatusNoContent)
			return
		}
		for _, ctx := range markerContexts {
			switch req.URL.Path {
			case "/e2e-marker-" + ctx + ".js":
				securityHeaders(rw.Header())
				rw.Header().Set("Content-Type", "text/javascript; charset=utf-8")
				_, _ = rw.Write([]byte(markerJS))
				return
			case "/e2e-frame-" + ctx + ".html":
				securityHeaders(rw.Header())
				rw.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = rw.Write([]byte(`<!doctype html><p>FRAME</p><script src="/e2e-marker-` + ctx + `.js"></script>`))
				return
			}
		}
		next.ServeHTTP(rw, req)
	})
}

var e2eOut sync.Mutex

var (
	refusedFirst = make(chan struct{})
	firstRefusal sync.Once
)

func e2eLog(format string, args ...any) {
	e2eOut.Lock()
	defer e2eOut.Unlock()
	_, _ = fmt.Fprintf(os.Stdout, format+"\n", args...)
}

func extraServices() []application.Service {
	return nil
}

func testBuildArmed() error {
	if os.Getenv(e2eOptIn) != "1" {
		return errors.New("binario de teste e2e: recusa abrir sem " + e2eOptIn + "=1")
	}
	served := func(path string, status int) {
		e2eLog("E2E-SERVED %s %d", path, status)
		if path == "/" && status == http.StatusServiceUnavailable {
			firstRefusal.Do(func() { close(refusedFirst) })
		}
	}
	servedRequest.Store(&served)
	return nil
}

func beforeGuard() error {
	switch os.Getenv("LAZYKUBE_E2E_GUARD") {
	case "delay":
		select {
		case <-refusedFirst:
		case <-time.After(30 * time.Second):
			return errors.New("a navegacao inicial nao chegou ao gate durante o atraso")
		}
		time.Sleep(2 * time.Second)
	case "fail":
		return errors.New("falha injetada na instalacao da guarda")
	}
	return nil
}

func guardInstalled() {
	e2eLog("E2E-GUARD")
}

func runtimeReadySeen() {
	e2eLog("E2E-READY")
}

func profileReady(dir string) {
	e2eLog("E2E-PROFILE %s", dir)
}

func afterReady(app *application.App, win *application.WebviewWindow) {
	report := func(uri string) {
		e2eLog("E2E-BLOCKED %s", uri)
		if strings.Contains(uri, "/e2e-report") {
			go func() {
				time.Sleep(300 * time.Millisecond)
				app.Quit()
			}()
		}
	}
	blockedNavigation.Store(&report)
	go func() {
		time.Sleep(500 * time.Millisecond)
		win.ExecJS(probeJS)
	}()
}
