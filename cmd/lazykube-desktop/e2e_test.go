//go:build e2e

package main

import (
	"bufio"
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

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

func socketsOf(t *testing.T, pids []int) []string {
	t.Helper()
	var found []string
	for _, args := range [][]string{{"-H", "-a", "-n", "-p", "-t", "-u", "-w"}, {"-H", "-l", "-n", "-p", "-x"}} {
		out, err := exec.Command("ss", args...).Output()
		if err != nil {
			t.Fatalf("ss %v: %v", args, err)
		}
		for _, line := range strings.Split(string(out), "\n") {
			for _, pid := range pids {
				if strings.Contains(line, "pid="+strconv.Itoa(pid)+",") {
					found = append(found, strings.Join(strings.Fields(line), " "))
				}
			}
		}
	}
	return found
}

func TestDesktopE2E(t *testing.T) {
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		t.Skip("needs a graphical session")
	}
	if _, err := exec.LookPath("ss"); err != nil {
		t.Skip("needs ss to list sockets")
	}
	bin := filepath.Join(t.TempDir(), "lazykube-desktop-e2e")
	build := exec.Command("go", "build", "-tags", "production,gtk3,e2e", "-trimpath", "-o", bin, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=1")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	home := t.TempDir()
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(), "KUBECONFIG=/dev/null", "HOME="+home, "XDG_CONFIG_HOME="+home, "XDG_DATA_HOME="+home, "XDG_CACHE_HOME="+home)
	if os.Getenv("DISPLAY") != "" {
		cmd.Env = append(cmd.Env, "GDK_BACKEND=x11")
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	lines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 64<<10), 64<<10)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
		done <- cmd.Wait()
	}()
	t.Cleanup(func() { _ = cmd.Process.Kill() })

	var sampled int
	var blocked []string
	var report string
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(45 * time.Second)
	for report == "" {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatalf("the app exited before the probe reported; blocked so far %v", blocked)
			}
			uri, found := strings.CutPrefix(line, "E2E-BLOCKED ")
			if !found {
				continue
			}
			if strings.Contains(uri, "/e2e-report") {
				report = uri
			} else {
				blocked = append(blocked, uri)
			}
		case <-tick.C:
			tree := processTree(cmd.Process.Pid)
			if s := socketsOf(t, tree); len(s) > 0 {
				t.Fatalf("the desktop process tree %v holds network or listening sockets: %v", tree, s)
			}
			sampled++
		case <-deadline:
			t.Fatal("no probe report within 45s")
		}
	}
	if sampled < 4 {
		t.Fatalf("sockets sampled only %d times", sampled)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the app did not exit cleanly: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the app did not exit after the probe")
	}
	if _, err := os.Stat("/proc/" + strconv.Itoa(cmd.Process.Pid)); err == nil {
		t.Fatal("the app process is still alive after exit")
	}

	u, err := url.Parse(report)
	if err != nil {
		t.Fatal(err)
	}
	var r map[string]any
	if err := json.Unmarshal([]byte(u.Query().Get("r")), &r); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"rendered": "overview", "incidents": 5.0, "changes": 8.0, "capacity": 2.0, "nodes": "1",
		"fontTitle": true, "fontText": true, "fontMono": true,
		"eval": "bloqueado", "newFunction": "bloqueado", "inlineScript": "bloqueado", "inlineStyle": "bloqueado",
		"fetchExternal": "bloqueado", "img": "bloqueado", "iframeSrcdoc": "bloqueado", "iframeSelf": "bloqueado", "windowOpen": "bloqueado",
		"bridgeClipboard": 403.0, "bridgeBrowserOpen": 403.0, "bridgeWindowClose": 403.0, "bridgeUnknownMethod": 403.0, "bridgeWithArgs": 403.0,
		"bridgeOverview": 200.0, "callInfo": "ok", "customJS": 404.0, "unknownAsset": 404.0, "cspHeader": contentSecurityPolicy,
	}
	for k, v := range want {
		if r[k] != v {
			t.Errorf("%s = %v, want %v", k, r[k], v)
		}
	}
	for _, uri := range []string{"https://example.com/navegacao-externa"} {
		if !strings.Contains(strings.Join(blocked, " "), uri) {
			t.Errorf("navigation to %s was not blocked by the native guard: %v", uri, blocked)
		}
	}
	t.Logf("sockets sampled %d times, all empty; blocked navigations %v", sampled, blocked)
}
