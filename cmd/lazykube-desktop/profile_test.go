//go:build linux

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func deadPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

func TestProfileIsPrivateRedirectedAndRemoved(t *testing.T) {
	base := t.TempDir()
	if err := os.Chmod(base, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", base)
	t.Setenv("XDG_DATA_HOME", "/nao/usar")
	t.Setenv("XDG_CACHE_HOME", "/nao/usar")
	p, err := isolateProfile()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(p.dir) != base {
		t.Fatalf("profile outside the runtime dir: %s", p.dir)
	}
	if owner, ok := profileOwner(filepath.Base(p.dir)); !ok || owner != os.Getpid() {
		t.Fatalf("profile name does not carry the pid: %s", p.dir)
	}
	for env, sub := range map[string]string{"XDG_DATA_HOME": "data", "XDG_CACHE_HOME": "cache"} {
		dir := os.Getenv(env)
		if dir != filepath.Join(p.dir, sub) {
			t.Fatalf("%s = %s", env, dir)
		}
		if !privateBase(dir) {
			t.Fatalf("%s is not private", dir)
		}
	}
	if !privateBase(p.dir) {
		t.Fatal("profile root is not private")
	}
	if err := os.WriteFile(filepath.Join(os.Getenv("XDG_DATA_HOME"), "sentinela"), []byte("SENTINELA"), 0o600); err != nil {
		t.Fatal(err)
	}
	p.remove()
	if _, err := os.Stat(p.dir); !os.IsNotExist(err) {
		t.Fatalf("profile survived removal: %v", err)
	}
}

func TestProfileFallsBackWhenRuntimeDirIsNotPrivate(t *testing.T) {
	open := t.TempDir()
	if err := os.Chmod(open, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", open)
	if got := profileBase(); got == open {
		t.Fatal("a group or world readable runtime dir is used")
	}
	t.Setenv("XDG_RUNTIME_DIR", "relativo")
	if got := profileBase(); got == "relativo" {
		t.Fatal("a relative runtime dir is used")
	}
}

func TestSweepRemovesOnlyStaleProfilesOfThisApp(t *testing.T) {
	base := t.TempDir()
	dead := deadPID(t)
	mk := func(name string, mode os.FileMode) string {
		dir := filepath.Join(base, name)
		if err := os.Mkdir(dir, mode); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "x"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	stale := mk(profilePrefix+strconv.Itoa(dead)+"-1", 0o700)
	live := mk(profilePrefix+strconv.Itoa(os.Getppid())+"-1", 0o700)
	mine := mk(profilePrefix+strconv.Itoa(os.Getpid())+"-1", 0o700)
	open := mk(profilePrefix+strconv.Itoa(dead)+"-2", 0o755)
	other := mk("outro-"+strconv.Itoa(dead)+"-1", 0o700)
	garbage := mk(profilePrefix+"abc-1", 0o700)
	target := mk("alvo", 0o700)
	link := filepath.Join(base, profilePrefix+strconv.Itoa(dead)+"-3")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	sweepStale(base)
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Error("stale profile of a dead process survived")
	}
	for _, keep := range []string{live, mine, open, other, garbage, target, link} {
		if _, err := os.Lstat(keep); err != nil {
			t.Errorf("%s was removed: %v", keep, err)
		}
	}
	if _, err := os.Stat(filepath.Join(target, "x")); err != nil {
		t.Error("sweep followed a symlink")
	}
}

func TestRemoveWaitsForChildProcessesThatStillWriteToTheProfile(t *testing.T) {
	base := t.TempDir()
	if err := os.Chmod(base, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", base)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	p, err := isolateProfile()
	if err != nil {
		t.Fatal(err)
	}
	late := filepath.Join(p.dir, "data", "tardio")
	writer := exec.Command("sh", "-c", "sleep 0.5; mkdir -p \"$0\" && echo x > \"$0/f\"", late)
	if err := writer.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_, _ = writer.Process.Wait()
		close(done)
	}()
	p.remove()
	<-done
	if _, err := os.Stat(p.dir); !os.IsNotExist(err) {
		t.Fatalf("a child that wrote after the app quit left the profile behind: %v", err)
	}
}

func TestRemoveStopsChildrenThatOutliveTheWait(t *testing.T) {
	base := t.TempDir()
	if err := os.Chmod(base, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", base)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	p, err := isolateProfile()
	if err != nil {
		t.Fatal(err)
	}
	late := filepath.Join(p.dir, "data", "tardio")
	writer := exec.Command("sh", "-c", "trap 'exit 0' TERM; sleep 30 & wait; mkdir -p \"$0\"", late)
	if err := writer.Start(); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	p.remove()
	_ = writer.Wait()
	if elapsed := time.Since(start); elapsed > childExitTimeout+childKillTimeout+time.Second {
		t.Fatalf("remove took %v", elapsed)
	}
	if _, err := os.Stat(p.dir); !os.IsNotExist(err) {
		t.Fatalf("profile left behind: %v", err)
	}
}
