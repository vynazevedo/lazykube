package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestBuildScriptPinsTheReleaseTags(t *testing.T) {
	script, err := os.ReadFile("build.sh")
	if err != nil {
		t.Fatal(err)
	}
	tags := regexp.MustCompile(`-tags (\S+)`).FindAllSubmatch(script, -1)
	if len(tags) != 1 || string(tags[0][1]) != "production,gtk3" {
		t.Fatalf("build.sh must build with exactly -tags production,gtk3: %q", tags)
	}
}

func TestReleaseBuildCarriesNoTestCode(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the release binary")
	}
	bin := filepath.Join(t.TempDir(), "lazykube-desktop")
	build := exec.Command("./build.sh", bin)
	build.Env = append(os.Environ(), "VERSION=v0.0.0-teste")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build.sh: %v\n%s", err, out)
	}
	info, err := exec.Command("go", "version", "-m", bin).Output()
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`(?m)^\s+build\s+-tags=production,gtk3$`).Match(info) {
		t.Fatalf("release build info does not carry exactly production,gtk3:\n%s", info)
	}
	if !regexp.MustCompile(`(?m)^\s+build\s+CGO_ENABLED=1$`).Match(info) {
		t.Fatalf("release build is not the cgo build:\n%s", info)
	}
	b, err := os.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"E2E-BLOCKED", "E2E-SERVED", "e2e-report", "LAZYKUBE_DESKTOP_E2E", "LAZYKUBE_E2E_GUARD", "navegacao-externa", "e2e-marker", "e2e-frame-"} {
		if bytes.Contains(b, []byte(marker)) {
			t.Errorf("release binary contains test marker %q", marker)
		}
	}
	if !bytes.Contains(b, []byte("v0.0.0-teste")) {
		t.Error("build.sh did not stamp the version")
	}
}

func TestBuildScriptRejectsUnsafeVersions(t *testing.T) {
	for _, v := range []string{"x y", "$(id)", "-X main.x=1", "a;b", "../v", "v1\nx"} {
		cmd := exec.Command("./build.sh", filepath.Join(t.TempDir(), "nunca"))
		cmd.Env = append(os.Environ(), "VERSION="+v)
		out, err := cmd.CombinedOutput()
		if err == nil || !bytes.Contains(out, []byte("VERSION invalida")) {
			t.Errorf("VERSION=%q accepted: %v %s", v, err, out)
		}
	}
}

func TestBuildScriptIsExecutableAsTheReadmeSays(t *testing.T) {
	out, err := exec.Command("git", "ls-files", "-s", "--", "build.sh").Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	if mode, _, _ := strings.Cut(string(out), " "); mode != "100755" {
		t.Fatalf("build.sh is %q in git, the README runs ./build.sh and needs 100755", mode)
	}
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), "./build.sh") {
		t.Fatal("README no longer documents ./build.sh; keep the mode check in step")
	}
}
