//go:build e2e && linux

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"image/png"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestMain(m *testing.M) {
	switch os.Getenv(netwatchChildEnv) {
	case "1":
		netwatchChild()
	case "ptrace":
		ptraceChild()
	case "probe":
		seccompListenerProbe()
	}
	os.Exit(m.Run())
}

func requireGraphicalLinux(t *testing.T) {
	t.Helper()
	if runtime.GOARCH != "amd64" {
		t.Fatalf("the seccomp observer is written for amd64, got %s", runtime.GOARCH)
	}
	if os.Getenv("DISPLAY") == "" {
		t.Fatal("the desktop e2e suite needs an X11 display (use xvfb-run in CI); it never skips")
	}
	for _, tool := range []string{"xwininfo", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("the desktop e2e suite needs %s", tool)
		}
	}
}

func processTree(pid int) []int {
	out := []int{pid}
	tasks, _ := filepath.Glob("/proc/" + strconv.Itoa(pid) + "/task/*/children")
	for _, task := range tasks {
		b, _ := os.ReadFile(task)
		for _, f := range strings.Fields(string(b)) {
			if child, err := strconv.Atoi(f); err == nil {
				out = append(out, processTree(child)...)
			}
		}
	}
	return out
}

func viewable() bool {
	out, err := exec.Command("xwininfo", "-name", "lazykube").CombinedOutput()
	return err == nil && bytes.Contains(out, []byte("IsViewable"))
}

var (
	buildOnce sync.Once
	bins      = map[string]string{}
	buildErr  error
)

func binaries(t *testing.T) (release, probe string) {
	t.Helper()
	buildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "lazykube-desktop-e2e-bin-")
		if err != nil {
			buildErr = err
			return
		}
		bins["release"] = filepath.Join(dir, "lazykube-desktop")
		if out, err := exec.Command("./build.sh", bins["release"]).CombinedOutput(); err != nil {
			buildErr = &exec.ExitError{Stderr: out}
			return
		}
		bins["probe"] = filepath.Join(dir, "lazykube-desktop-e2e")
		build := exec.Command("go", "build", "-tags", "production,gtk3,e2e", "-trimpath", "-o", bins["probe"], ".")
		build.Env = append(os.Environ(), "CGO_ENABLED=1")
		if out, err := build.CombinedOutput(); err != nil {
			buildErr = &exec.ExitError{Stderr: out}
		}
	})
	if buildErr != nil {
		t.Fatalf("build: %v %s", buildErr, buildErr.(*exec.ExitError).Stderr)
	}
	return bins["release"], bins["probe"]
}

type session struct {
	home, runtimeDir string
	w                *watched
	lines            chan string
	stdout           []string
	stderr           bytes.Buffer
	baseFilters      int
	filtered         map[int]string
	sawViewable      bool
}

func launch(t *testing.T, bin string, env ...string) *session {
	t.Helper()
	s := &session{home: t.TempDir(), runtimeDir: t.TempDir(), lines: make(chan string, 256), filtered: map[int]string{}, baseFilters: seccompFilters(os.Getpid())}
	if err := os.Chmod(s.runtimeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(), "KUBECONFIG=/dev/null", "HOME="+s.home, "XDG_RUNTIME_DIR="+s.runtimeDir,
		"XDG_CONFIG_HOME="+filepath.Join(s.home, ".config"), "XDG_DATA_HOME="+filepath.Join(s.home, ".local/share"),
		"XDG_CACHE_HOME="+filepath.Join(s.home, ".cache"), "GDK_BACKEND=x11")
	cmd.Env = append(cmd.Env, env...)
	cmd.Stderr = &s.stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	w, err := startWatched(cmd)
	if err != nil {
		t.Fatal(err)
	}
	s.w = w
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = w.Wait(10 * time.Second)
	})
	go func() {
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 256<<10), 256<<10)
		for sc.Scan() {
			s.lines <- sc.Text()
		}
		close(s.lines)
	}()
	return s
}

func (s *session) sample() {
	if s.w.Mode == "ptrace" {
		if viewable() {
			s.sawViewable = true
		}
		return
	}
	for _, pid := range processTree(s.w.Cmd.Process.Pid) {
		if _, ok := s.filtered[pid]; ok {
			continue
		}
		comm, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
		name := strings.TrimSpace(string(comm))
		if n := seccompFilters(pid); n > s.baseFilters {
			s.filtered[pid] = name
		} else if n >= 0 {
			s.filtered[pid] = "SEM FILTRO " + name
		}
	}
	if viewable() {
		s.sawViewable = true
	}
}

func (s *session) until(t *testing.T, timeout time.Duration, stop func(string) bool) {
	t.Helper()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(timeout)
	for {
		select {
		case line, ok := <-s.lines:
			if !ok {
				return
			}
			s.stdout = append(s.stdout, line)
			if stop != nil && stop(line) {
				return
			}
		case <-tick.C:
			s.sample()
			if stop == nil && s.sawViewable {
				return
			}
		case <-deadline:
			t.Fatalf("timeout; stdout so far %v; stderr %s", s.stdout, s.stderr.String())
		}
	}
}

func (s *session) finish(t *testing.T) int {
	t.Helper()
	for line := range s.lines {
		s.stdout = append(s.stdout, line)
	}
	if err := s.w.Wait(20 * time.Second); err != nil {
		t.Fatalf("observer: %v", err)
	}
	code := s.w.Cmd.ProcessState.ExitCode()
	for _, pid := range []int{s.w.Cmd.Process.Pid} {
		if _, err := os.Stat("/proc/" + strconv.Itoa(pid)); err == nil {
			t.Errorf("pid %d still alive after the observer saw the tree end", pid)
		}
	}
	return code
}

func (s *session) assertNoNetwork(t *testing.T) {
	t.Helper()
	events := s.w.Events()
	if len(events) == 0 {
		t.Fatal("the observer recorded nothing: instrumentation is broken (X11 alone needs a unix connect)")
	}
	for _, v := range s.w.Violations() {
		t.Errorf("network or listening syscall: %s", v)
	}
	covered := s.filtered
	if s.w.Mode == "ptrace" {
		covered = s.w.Traced()
	}
	var webProcess, networkProcess bool
	for pid, name := range covered {
		if strings.HasPrefix(name, "SEM FILTRO") {
			t.Errorf("process %d escaped the filter: %s", pid, name)
		}
		webProcess = webProcess || strings.HasPrefix(name, "WebKitWebProces")
		networkProcess = networkProcess || strings.HasPrefix(name, "WebKitNetworkPr")
	}
	if !webProcess || !networkProcess {
		t.Errorf("both WebKit child processes must be seen under the observer: %v", covered)
	}
	counts := map[string]int{}
	var unixPeers []string
	for _, e := range events {
		counts[e.Comm+" "+e.Call+" family="+strconv.Itoa(e.Family)]++
		if e.Call == "connect" && e.Family == syscall.AF_UNIX && !slices.Contains(unixPeers, e.Detail) {
			unixPeers = append(unixPeers, e.Detail)
		}
	}
	t.Logf("observer %s: %d socket syscalls across %d processes %v: %v; unix peers %v", s.w.Mode, len(events), len(covered), covered, counts, unixPeers)
}

func (s *session) assertProfileGone(t *testing.T) {
	t.Helper()
	entries, _ := os.ReadDir(s.runtimeDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), profilePrefix) {
			t.Errorf("profile left behind: %s", e.Name())
		}
	}
	_ = filepath.WalkDir(s.home, func(p string, d fs.DirEntry, err error) error {
		if err == nil && strings.Contains(p, "lazykube") {
			t.Errorf("the app wrote into HOME: %s", p)
		}
		return nil
	})
}

func TestReleaseBinaryOpensNoNetworkSocketFromExecToExit(t *testing.T) {
	requireGraphicalLinux(t)
	release, _ := binaries(t)
	s := launch(t, release)
	s.until(t, 30*time.Second, nil)
	end := time.Now().Add(3 * time.Second)
	for time.Now().Before(end) {
		s.sample()
		time.Sleep(100 * time.Millisecond)
	}
	if err := s.w.Cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if code := s.finish(t); code != 0 {
		t.Fatalf("release binary exit %d; stderr %s", code, s.stderr.String())
	}
	if len(s.stdout) != 0 {
		t.Errorf("release binary wrote to stdout: %v", s.stdout)
	}
	s.assertNoNetwork(t)
	s.assertProfileGone(t)
}

func probeReport(t *testing.T, s *session) map[string]any {
	t.Helper()
	for _, line := range s.stdout {
		uri, ok := strings.CutPrefix(line, "E2E-BLOCKED ")
		if !ok || !strings.Contains(uri, "/e2e-report") {
			continue
		}
		u, err := url.Parse(uri)
		if err != nil {
			t.Fatal(err)
		}
		var r map[string]any
		if err := json.Unmarshal([]byte(u.Query().Get("r")), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	t.Fatalf("no probe report in %v", s.stdout)
	return nil
}

func assertGuardFirst(t *testing.T, s *session) {
	t.Helper()
	guard := slices.Index(s.stdout, "E2E-GUARD")
	for i, line := range s.stdout {
		rest, ok := strings.CutPrefix(line, "E2E-SERVED ")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) != 2 {
			t.Fatalf("bad served line %q", line)
		}
		if f[1] != "503" && (guard < 0 || i < guard) {
			t.Errorf("served %s with %s before the guard was confirmed", f[0], f[1])
		}
		if guard >= 0 && i > guard && f[1] == "503" {
			t.Errorf("served %s with 503 after the guard", f[0])
		}
	}
}

func captureWindow(t *testing.T, dir, ack, state string) {
	t.Helper()
	out, err := exec.Command("xwininfo", "-name", "lazykube").Output()
	if err != nil {
		t.Fatal(err)
	}
	id := regexp.MustCompile(`Window id: (0x[0-9a-fA-F]+)`).FindSubmatch(out)
	if len(id) != 2 || !bytes.Contains(out, []byte("IsViewable")) {
		t.Fatalf("window is not viewable: %s", out)
	}
	path := filepath.Join(dir, state+".png")
	if out, err := exec.Command("python3", "-I", "e2e_capture.py", string(id[1]), path).CombinedOutput(); err != nil {
		t.Fatalf("capture %s: %v: %s", state, err, out)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	config, err := png.DecodeConfig(f)
	_ = f.Close()
	if err != nil || config.Width < 720 || config.Height < 520 {
		t.Fatalf("invalid capture %s: %+v %v", state, config, err)
	}
	if err := os.WriteFile(filepath.Join(ack, state), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestProbeInsideTheWebView(t *testing.T) {
	requireGraphicalLinux(t)
	_, probe := binaries(t)
	dir := os.Getenv("LAZYKUBE_E2E_SCREENSHOTS")
	var ack string
	if dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		ack = t.TempDir()
	}
	s := launch(t, probe, e2eOptIn+"=1", "LAZYKUBE_E2E_CAPTURE_ACK="+ack)
	var captured []string
	var profileDir string
	sentinelInProfile := false
	s.until(t, 120*time.Second, func(line string) bool {
		if state, ok := strings.CutPrefix(line, "E2E-CAPTURE "); ok {
			if dir == "" || !slices.Contains([]string{"overview", "topologia-estavel", "topologia-rollout"}, state) || slices.Contains(captured, state) {
				t.Fatalf("unexpected capture %q", state)
			}
			captureWindow(t, dir, ack, state)
			captured = append(captured, state)
		}
		if dir, ok := strings.CutPrefix(line, "E2E-PROFILE "); ok {
			profileDir = dir
		}
		if strings.Contains(line, "/e2e-report") {
			_ = filepath.WalkDir(profileDir, func(p string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					if b, _ := os.ReadFile(p); bytes.Contains(b, []byte("SENTINELA-LOCAL")) || bytes.Contains(b, []byte("svclb-traefik")) {
						sentinelInProfile = true
					}
				}
				return nil
			})
			return true
		}
		return false
	})
	if dir != "" && !slices.Equal(captured, []string{"overview", "topologia-estavel", "topologia-rollout"}) {
		t.Fatalf("missing captures: %v", captured)
	}
	if code := s.finish(t); code != 0 {
		t.Fatalf("probe binary exit %d; stderr %s", code, s.stderr.String())
	}
	if profileDir == "" || filepath.Dir(profileDir) != s.runtimeDir {
		t.Fatalf("profile not in the private runtime dir: %q", profileDir)
	}
	if _, err := os.Stat(profileDir); !os.IsNotExist(err) {
		t.Errorf("profile %s survived a clean exit", profileDir)
	}
	t.Logf("sentinel reached the private profile while running: %v", sentinelInProfile)
	s.assertNoNetwork(t)
	s.assertProfileGone(t)
	assertGuardFirst(t, s)
	r := probeReport(t, s)
	want := map[string]any{
		"rendered": "overview", "incidents": 5.0, "changes": 8.0, "capacity": 2.0, "nodes": "1",
		"eval": "bloqueado", "newFunction": "bloqueado", "inlineScript": "bloqueado", "inlineStyle": "bloqueado",
		"fetchExternal": "bloqueado", "img": "bloqueado", "iframeSrcdoc": "bloqueado", "iframeSelf": "bloqueado", "windowOpen": "bloqueado",
		"bridgeClipboard": 403.0, "bridgeBrowserOpen": 403.0, "bridgeWindowClose": 403.0, "bridgeUnknownMethod": 403.0, "bridgeWithArgs": 403.0,
		"bridgeOverview": 200.0, "callInfo": "ok", "customJS": 404.0, "unknownAsset": 404.0, "cspHeader": contentSecurityPolicy,
		"nativeHandler": "presente", "nativeSent": 22.0, "nativeFlood": 20000.0, "nativeHuge": "enviado",
		"afterNative": "ok", "afterNativeRendered": "overview", "framesBefore": 0.0,
		"topology": "ready", "topoOverviewHidden": true, "topoColumns": "Entrada,Serviço,Workload,Revisões,Pods",
		"topoNodes": 9.0, "topoEdges": 10.0, "topoVisible": true, "topoBrokenNodes": 3.0, "topoAttentionEdges": 1.0,
		"topoLinks": 13.0, "topoDetail": "checkout-9c2d-x", "topoSelectedEdges": 2.0, "topoBack": true,
		"topoFits": true, "topoScaleOk": true, "topoCrossings": 0.0, "topoRelationVsTarget": "resolvida/quebrado", "topoSelectedInView": true,
	}
	for k, v := range want {
		if r[k] != v {
			t.Errorf("%s = %v, want %v", k, r[k], v)
		}
	}
	t.Logf("window size before and after native messages: %v -> %v", r["sizeBefore"], r["sizeAfter"])
	between := func(from, to string) int {
		start, end := -1, -1
		for i, line := range s.stdout {
			if strings.HasSuffix(line, "/e2e-mark?"+from) {
				start = i
			}
			if strings.HasSuffix(line, "/e2e-mark?"+to) {
				end = i
			}
		}
		if start < 0 || end < start {
			t.Fatalf("markers %s and %s missing from %v", from, to, s.stdout)
		}
		n := 0
		for _, line := range s.stdout[start:end] {
			if line == "E2E-READY" {
				n++
			}
		}
		return n
	}
	if n := between("main-start", "main-end"); n != 0 {
		t.Errorf("a repeated runtime:ready from the page reached Wails %d times; the gate allows one per committed document", n)
	}
	guarded, ready := false, 0
	for _, line := range s.stdout {
		if line == "E2E-GUARD" {
			guarded = true
		}
		if guarded && line == "E2E-READY" {
			ready++
		}
	}
	if ready != 1 {
		t.Errorf("after the guard the page sent runtime:ready many times (burst, duplicates, marker) and Wails must see exactly one, saw %d", ready)
	}
	assertEmbeddedFonts(t, s, r)
	assertNoFrameSurvives(t, r)
	assertFrameCodeNeverRuns(t, s, r)
	var blocked []string
	for _, line := range s.stdout {
		if uri, ok := strings.CutPrefix(line, "E2E-BLOCKED "); ok && !strings.Contains(uri, "/e2e-report") && !strings.Contains(uri, "/e2e-mark") {
			blocked = append(blocked, uri)
		}
	}
	if !slices.Contains(blocked, "https://example.com/navegacao-externa") {
		t.Errorf("native guard did not block the external navigation: %v", blocked)
	}
}

func TestDelayedGuardServesNothingBeforeItIsConfirmed(t *testing.T) {
	requireGraphicalLinux(t)
	_, probe := binaries(t)
	s := launch(t, probe, e2eOptIn+"=1", "LAZYKUBE_E2E_GUARD=delay")
	var early []string
	guarded := false
	s.until(t, 120*time.Second, func(line string) bool {
		if line == "E2E-GUARD" {
			guarded = true
		}
		if !guarded && strings.HasPrefix(line, "E2E-SERVED ") {
			early = append(early, line)
		}
		if !guarded && s.sawViewable {
			t.Error("window became visible before the guard")
		}
		return strings.Contains(line, "/e2e-report")
	})
	if code := s.finish(t); code != 0 {
		t.Fatalf("exit %d; stderr %s", code, s.stderr.String())
	}
	if !slices.Contains(early, "E2E-SERVED / 503") {
		t.Errorf("the initial navigation must reach the gate and get nothing while the guard is delayed: %v", early)
	}
	assertGuardFirst(t, s)
	if r := probeReport(t, s); r["rendered"] != "overview" {
		t.Errorf("the page loads once the guard is in place: %v", r["rendered"])
	}
	s.assertNoNetwork(t)
}

func TestFailedGuardExitsWithoutContentOrWindow(t *testing.T) {
	requireGraphicalLinux(t)
	_, probe := binaries(t)
	s := launch(t, probe, e2eOptIn+"=1", "LAZYKUBE_E2E_GUARD=fail")
	s.until(t, 30*time.Second, func(string) bool { return false })
	if code := s.finish(t); code != 1 {
		t.Fatalf("a failed guard must exit 1, got %d", code)
	}
	if !strings.Contains(s.stderr.String(), "guarda de navegacao nao instalada") {
		t.Errorf("stderr does not explain the failure: %s", s.stderr.String())
	}
	if s.sawViewable {
		t.Error("the window became visible without a guard")
	}
	for _, line := range s.stdout {
		if strings.HasPrefix(line, "E2E-SERVED ") && !strings.HasSuffix(line, " 503") {
			t.Errorf("content served without a guard: %s", line)
		}
		if line == "E2E-GUARD" {
			t.Error("guard reported as installed")
		}
	}
	s.assertProfileGone(t)
	for _, v := range s.w.Violations() {
		t.Errorf("network syscall: %s", v)
	}
}

func TestProbeBinaryRefusesWithoutOptIn(t *testing.T) {
	requireGraphicalLinux(t)
	_, probe := binaries(t)
	cmd := exec.Command(probe)
	cmd.Env = append(os.Environ(), "KUBECONFIG=/dev/null", e2eOptIn+"=")
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || !bytes.Contains(out, []byte("recusa abrir sem "+e2eOptIn)) {
		t.Fatalf("probe binary without opt-in: %v %s", err, out)
	}
}

func TestObserverCatchesListenersAndInetSocketsInGrandchildren(t *testing.T) {
	requireGraphicalLinux(t)
	script := `import socket, os
s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
s.bind(("127.0.0.1", 0)); s.listen(1)
u = socket.socket(socket.AF_INET6, socket.SOCK_DGRAM)
x = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
x.bind("\0lazykube-netwatch-controle"); x.listen(1)
`
	cmd := exec.Command("/bin/sh", "-c", "python3 -I -c \"$0\"", script)
	w, err := startWatched(cmd)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Wait(30 * time.Second); err != nil {
		t.Fatal(err)
	}
	if code := cmd.ProcessState.ExitCode(); code != 0 {
		t.Fatalf("control script exit %d", code)
	}
	var got []string
	for _, v := range w.Violations() {
		got = append(got, v.Comm+" "+v.Call+" "+strconv.Itoa(v.Family))
	}
	for _, want := range []string{"python3 socket 2", "python3 bind 2", "python3 listen -1", "python3 socket 10"} {
		if !slices.Contains(got, want) {
			t.Errorf("observer missed %q in %v", want, got)
		}
	}
	if listens := strings.Count(strings.Join(got, "\n"), "listen"); listens != 2 {
		t.Errorf("both the inet and the unix listen are violations, got %d: %v", listens, got)
	}
}

func TestObserverFailsClosedWhenInstrumentationIsMissing(t *testing.T) {
	requireGraphicalLinux(t)
	cmd := exec.Command("/bin/true")
	cmd.Env = append(os.Environ(), netwatchBreakEnv+"=1")
	if _, err := startWatched(cmd); err == nil || !strings.Contains(err.Error(), "instrumentacao seccomp nao instalada") {
		t.Fatalf("missing instrumentation must be an error, got %v", err)
	}
}

var embeddedFaces = []string{
	"Inter 400 loaded", "Inter 500 loaded", "Inter 600 loaded",
	"JetBrains Mono 400 loaded", "JetBrains Mono 600 loaded",
	"Space Grotesk 500 loaded", "Space Grotesk 700 loaded",
}

func assertEmbeddedFonts(t *testing.T, s *session, r map[string]any) {
	t.Helper()
	var faces []string
	if list, ok := r["fontFaces"].([]any); ok {
		for _, f := range list {
			if v, ok := f.(string); ok {
				faces = append(faces, v)
			}
		}
	}
	if !slices.Equal(faces, embeddedFaces) {
		t.Errorf("font faces %v, want every embedded face loaded %v", faces, embeddedFaces)
	}
	used, _ := r["fontUsed"].(map[string]any)
	for slot, family := range map[string]string{"title": "Space Grotesk", "text": "Inter", "mono": "JetBrains Mono"} {
		if v, _ := used[slot].(string); !strings.HasPrefix(strings.Trim(v, `"' `), family) {
			t.Errorf("%s uses font %q, want the embedded %q first", slot, v, family)
		}
	}
	for _, file := range []string{"Inter-Regular", "Inter-Medium", "Inter-SemiBold", "JetBrainsMono-Regular", "JetBrainsMono-SemiBold", "SpaceGrotesk-Medium", "SpaceGrotesk-Bold"} {
		if !slices.Contains(s.stdout, "E2E-SERVED /fonts/"+file+".woff2 200") {
			t.Errorf("embedded font %s was not served to the WebView", file)
		}
	}
}

var shadowSurvivors = []string{"shadowOpenSrc", "shadowClosedSrc", "shadowOpenSrcdoc", "shadowClosedSrcdoc"}

func assertNoFrameSurvives(t *testing.T, r map[string]any) {
	t.Helper()
	frames, _ := r["frames"].(map[string]any)
	if len(frames) != 16 {
		t.Fatalf("frame attacks reported %d cases, want 16: %v", len(frames), frames)
	}
	for name, raw := range frames {
		c, _ := raw.(map[string]any)
		for k, want := range map[string]any{"frames": 0.0, "framesLater": 0.0, "content": "nenhum"} {
			if c[k] != want {
				t.Errorf("frame %s: %s = %v, want %v", name, k, c[k], want)
			}
		}
		if slices.Contains(shadowSurvivors, name) {
			if c["connectedLater"] != true {
				t.Errorf("frame %s: expected the documented shadow root survivor, got %v; update README and spec", name, c)
			}
			t.Logf("frame %s: survives in a shadow root as an empty about:blank; reachable only from main document code: parent %v, handler %v, runtime %v", name, c["parent"], c["handler"], c["runtime"])
			continue
		}
		for k, want := range map[string]any{"connected": false, "connectedLater": false, "parent": "sem acesso", "handler": "sem acesso"} {
			if c[k] != want {
				t.Errorf("frame %s: %s = %v, want %v", name, k, c[k], want)
			}
		}
		if v := c["runtime"]; v != "sem acesso" && v != "bloqueado" {
			t.Errorf("frame %s: runtime reached from the frame: %v", name, v)
		}
		if v := c["syncRuntime"]; v != nil && v != "bloqueado" {
			t.Errorf("frame %s: runtime call started in the creating task went through: %v", name, v)
		}
		t.Logf("frame %s: window in the creating task %v, parent %v, handler %v", name, c["sync"], c["syncParent"], c["syncHandler"])
	}
}

func TestObserverAgainstDescriptorsHandedInOverSCMRights(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Fatal("python3 is required for the descriptor passing target")
	}
	served, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = served.Close() }()
	connected, err := net.Dial("tcp", served.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = connected.Close() }()
	peer, err := served.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = peer.Close() }()
	ready, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ready.Close() }()
	sender, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sender.Close() }()
	sink, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sink.Close() }()
	files := make([]*os.File, 0, 3)
	for _, c := range []interface{ File() (*os.File, error) }{connected.(*net.TCPConn), ready.(*net.TCPListener), sender.(*net.UDPConn)} {
		f, err := c.File()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		files = append(files, f)
	}
	path := filepath.Join(t.TempDir(), "entrega.sock")
	handoff, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = handoff.Close() }()
	script := `import socket, os, sys
x = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
x.connect(sys.argv[1])
_, fds, _, _ = socket.recv_fds(x, 16, 3)
c, l, u = fds
os.write(c, b"write;")
socket.socket(fileno=c).send(b"send;")
ls = socket.socket(fileno=l)
ls.setblocking(False)
try:
    ls.accept()
except BlockingIOError:
    pass
us = socket.socket(fileno=u)
port = int(sys.argv[2])
us.sendto(b"sendto", ("127.0.0.1", port))
us.sendmsg([b"sendmsg"], [], 0, ("127.0.0.1", port))
`
	cmd := exec.Command("/bin/sh", "-c", "python3 -I -c \"$0\" \"$1\" \"$2\"", script, path, strconv.Itoa(sink.LocalAddr().(*net.UDPAddr).Port))
	w, err := startWatched(cmd)
	if err != nil {
		t.Fatal(err)
	}
	_ = handoff.SetDeadline(time.Now().Add(20 * time.Second))
	conn, err := handoff.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	fds := []int{int(files[0].Fd()), int(files[1].Fd()), int(files[2].Fd())}
	if _, _, err := conn.WriteMsgUnix([]byte("x"), unix.UnixRights(fds...), nil); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	if err := w.Wait(30 * time.Second); err != nil {
		t.Fatal(err)
	}
	if code := cmd.ProcessState.ExitCode(); code != 0 {
		t.Fatalf("descriptor target exit %d", code)
	}
	_ = peer.SetReadDeadline(time.Now().Add(5 * time.Second))
	stream := make([]byte, 64)
	n, _ := io.ReadAtLeast(peer, stream, len("write;send;"))
	var datagrams []string
	_ = sink.SetReadDeadline(time.Now().Add(5 * time.Second))
	for range 2 {
		buf := make([]byte, 64)
		m, _, err := sink.ReadFrom(buf)
		if err != nil {
			break
		}
		datagrams = append(datagrams, string(buf[:m]))
	}
	slices.Sort(datagrams)
	if string(stream[:n]) != "write;send;" || !slices.Equal(datagrams, []string{"sendmsg", "sendto"}) {
		t.Fatalf("the target did not use every received descriptor: stream %q, datagrams %v", stream[:n], datagrams)
	}
	var got []string
	for _, v := range w.Violations() {
		got = append(got, v.Call+" "+strconv.Itoa(v.Family))
	}
	slices.Sort(got)
	if want := []string{"accept4 -1", "sendto 2"}; !slices.Equal(got, want) {
		t.Fatalf("observer verdict on handed-in descriptors: %v, want exactly %v", got, want)
	}
	t.Logf("modo %s: detectado accept4 no listener recebido e sendto com endereco inet; nao detectado recvmsg com SCM_RIGHTS, write e send no TCP recebido ja conectado, sendmsg com endereco no UDP recebido", w.Mode)
}

var markedFrames = []string{"srcdoc", "sameOrigin", "shadowOpenSrc", "shadowClosedSrc", "shadowOpenSrcdoc", "shadowClosedSrcdoc"}

func assertFrameCodeNeverRuns(t *testing.T, s *session, r map[string]any) {
	t.Helper()
	var marks []string
	if list, ok := r["marks"].([]any); ok {
		for _, m := range list {
			if v, ok := m.(string); ok {
				marks = append(marks, v)
			}
		}
	} else {
		t.Fatal("probe did not report marker observations")
	}
	served := func(prefix string) []string {
		var out []string
		for _, line := range s.stdout {
			if p, ok := strings.CutPrefix(line, "E2E-SERVED "); ok && strings.HasPrefix(p, prefix) {
				out = append(out, p)
			}
		}
		return out
	}
	for _, want := range []string{"main:executou", "main:ponte-200", "main:topologia-200", "main:runtime-200", "main:nativo-presente"} {
		if !slices.Contains(marks, want) {
			t.Fatalf("positive control: the marker did not record %q in the main document, so its silence in frames proves nothing: %v", want, marks)
		}
		ctx, what, _ := strings.Cut(want, ":")
		if !slices.Contains(served("/e2e-marker/"), "/e2e-marker/"+ctx+"/"+what+" 404") {
			t.Fatalf("positive control: the marker request for %q never reached the app: %v", want, served("/e2e-marker/"))
		}
	}
	frames, _ := r["frames"].(map[string]any)
	for _, name := range markedFrames {
		if _, ok := frames[name]; !ok {
			t.Errorf("frame %s: no observation reported; missing evidence counts as failure", name)
			continue
		}
		for _, m := range marks {
			if strings.HasPrefix(m, name+":") {
				t.Errorf("frame %s ran code of its own: %s", name, m)
			}
		}
		if hits := served("/e2e-marker/" + name + "/"); len(hits) > 0 {
			t.Errorf("frame %s ran code of its own and reached the app: %v", name, hits)
		}
		t.Logf("frame %s: marker never ran; child document requests %v", name, append(served("/e2e-frame-"+name+"."), served("/e2e-marker-"+name+".")...))
	}
}
