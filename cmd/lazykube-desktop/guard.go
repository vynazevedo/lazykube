package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync/atomic"
)

const (
	runtimePath     = "/wails/runtime"
	runtimeJSPath   = "/wails/runtime.js"
	maxRuntimeBody  = 4 << 10
	callObject      = 0
	callBindingVerb = 0
)

const contentSecurityPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; font-src 'self'; connect-src 'self'; frame-src 'none'; child-src 'none'; worker-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; manifest-src 'none'; media-src 'none'"

var assetPaths = []string{
	"/",
	"/index.html",
	"/app.css",
	"/app.js",
	runtimeJSPath,
	"/fonts/Inter-Regular.woff2",
	"/fonts/Inter-Medium.woff2",
	"/fonts/Inter-SemiBold.woff2",
	"/fonts/SpaceGrotesk-Medium.woff2",
	"/fonts/SpaceGrotesk-Bold.woff2",
	"/fonts/JetBrainsMono-Regular.woff2",
	"/fonts/JetBrainsMono-SemiBold.woff2",
}

const facadePrefix = "github.com/vynazevedo/lazykube/internal/desktop.Facade."

var servedRequest atomic.Pointer[func(string, int)]

var guardReady atomic.Bool

var errGuardPending = errors.New("janela nativa ainda nao criada")

var boundMethods = []string{facadePrefix + "Info", facadePrefix + "Overview"}

const runtimeReadyMessage = "wails:runtime:ready"

var errMessageGate = errors.New("canal de mensagens nativas do Wails nao encontrado ou ambiguo")

type messageGate struct {
	ready atomic.Bool
}

func (g *messageGate) documentCommitted() {
	g.ready.Store(true)
}

func (g *messageGate) allow(msg string) bool {
	if msg == runtimeReadyMessage {
		return g.ready.CompareAndSwap(true, false)
	}
	return true
}

var nativeMessages messageGate

func allowedURI(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "wails" || u.Host != "localhost" || u.User != nil || u.Opaque != "" || u.Port() != "" {
		return false
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	return u.Path == "" || u.Path == "/" || u.Path == "/index.html"
}

func securityHeaders(h http.Header) {
	h.Set("Content-Security-Policy", contentSecurityPolicy)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Cross-Origin-Embedder-Policy", "require-corp")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), clipboard-read=(), clipboard-write=(), usb=(), serial=(), hid=(), bluetooth=(), payment=(), display-capture=(), fullscreen=()")
	h.Set("Cache-Control", "no-store")
}

func refuse(rw http.ResponseWriter, status int) {
	securityHeaders(rw.Header())
	rw.Header().Set("Content-Type", "text/plain; charset=utf-8")
	rw.WriteHeader(status)
	_, _ = io.WriteString(rw, http.StatusText(status))
}

type runtimeCall struct {
	Object *int            `json:"object"`
	Method *int            `json:"method"`
	Args   json.RawMessage `json:"args"`
}

type bindingCall struct {
	CallID     string            `json:"call-id"`
	MethodName string            `json:"methodName"`
	MethodID   uint32            `json:"methodID"`
	Args       []json.RawMessage `json:"args"`
}

func allowedRuntimeCall(body []byte) bool {
	var call runtimeCall
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&call); err != nil || dec.More() {
		return false
	}
	if call.Object == nil || call.Method == nil || *call.Object != callObject || *call.Method != callBindingVerb {
		return false
	}
	var binding bindingCall
	dec = json.NewDecoder(bytes.NewReader(call.Args))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&binding); err != nil || dec.More() {
		return false
	}
	return binding.CallID != "" && len(binding.CallID) <= 64 && binding.MethodID == 0 && len(binding.Args) == 0 && slices.Contains(boundMethods, binding.MethodName)
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

func guardMiddleware(next http.Handler) http.Handler {
	gated := testAssets(gateMiddleware(next))
	return http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		hook := servedRequest.Load()
		if hook == nil {
			gated.ServeHTTP(rw, req)
			return
		}
		rec := &statusRecorder{ResponseWriter: rw}
		gated.ServeHTTP(rec, req)
		(*hook)(req.URL.Path, rec.status)
	})
}

func gateMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		p := path.Clean("/" + req.URL.Path)
		switch {
		case !guardReady.Load():
			refuse(rw, http.StatusServiceUnavailable)
			return
		case p != req.URL.Path || req.URL.RawPath != "":
			refuse(rw, http.StatusNotFound)
			return
		case p == runtimePath:
			if req.Method != http.MethodPost || req.URL.RawQuery != "" || req.Header.Get("x-wails-chunk-id") != "" {
				refuse(rw, http.StatusForbidden)
				return
			}
			body, err := io.ReadAll(io.LimitReader(req.Body, maxRuntimeBody+1))
			if err != nil || len(body) > maxRuntimeBody || !allowedRuntimeCall(body) {
				refuse(rw, http.StatusForbidden)
				return
			}
			req.Body = io.NopCloser(bytes.NewReader(body))
			req.ContentLength = int64(len(body))
		case strings.HasPrefix(p, "/wails/") && p != runtimeJSPath:
			refuse(rw, http.StatusNotFound)
			return
		case req.Method != http.MethodGet && req.Method != http.MethodHead:
			refuse(rw, http.StatusMethodNotAllowed)
			return
		case !slices.Contains(assetPaths, p) || req.URL.RawQuery != "":
			refuse(rw, http.StatusNotFound)
			return
		}
		securityHeaders(rw.Header())
		next.ServeHTTP(rw, req)
	})
}
