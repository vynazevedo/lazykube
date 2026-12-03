//go:build linux

package main

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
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
	p, err := isolateProfile(func(err error) { t.Error(err) })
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
	if err := p.remove(); err != nil {
		t.Fatal(err)
	}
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
	if err := sweepStale(base); err != nil {
		t.Fatal(err)
	}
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
	p, err := isolateProfile(func(err error) { t.Error(err) })
	if err != nil {
		t.Fatal(err)
	}
	late := filepath.Join(p.dir, "data", "tardio")
	writer := exec.Command("sh", "-c", "sleep 0.5; mkdir -p \"$0\" && echo x > \"$0/f\"", late)
	startGroup(t, writer)
	done := make(chan struct{})
	go func() {
		_, _ = writer.Process.Wait()
		close(done)
	}()
	if err := p.remove(); err != nil {
		t.Fatal(err)
	}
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
	p, err := isolateProfile(func(err error) { t.Error(err) })
	if err != nil {
		t.Fatal(err)
	}
	late := filepath.Join(p.dir, "data", "tardio")
	writer := exec.Command("sh", "-c", "trap 'exit 0' TERM; sleep 30 & wait; mkdir -p \"$0\"", late)
	startGroup(t, writer)
	start := time.Now()
	if err := p.remove(); err != nil {
		t.Fatal(err)
	}
	_ = writer.Wait()
	if elapsed := time.Since(start); elapsed > childExitTimeout+childTermTimeout+childKillTimeout+time.Second {
		t.Fatalf("remove took %v", elapsed)
	}
	if _, err := os.Stat(p.dir); !os.IsNotExist(err) {
		t.Fatalf("profile left behind: %v", err)
	}
}

func startGroup(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pgid := cmd.Process.Pid
	t.Cleanup(func() {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		deadline := time.Now().Add(5 * time.Second)
		for {
			for {
				var ws unix.WaitStatus
				if pid, err := unix.Wait4(-pgid, &ws, unix.WNOHANG, nil); err != nil || pid <= 0 {
					break
				}
			}
			if err := syscall.Kill(-pgid, 0); errors.Is(err, syscall.ESRCH) {
				return
			}
			if time.Now().After(deadline) {
				t.Errorf("process group %d of %v survived SIGKILL", pgid, cmd.Args)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
}

func privateRuntime(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	if err := os.Chmod(base, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", base)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	return base
}

func shortTimeouts(t *testing.T) {
	t.Helper()
	exit, term, kill := childExitTimeout, childTermTimeout, childKillTimeout
	childExitTimeout, childTermTimeout, childKillTimeout = 200*time.Millisecond, 300*time.Millisecond, 2*time.Second
	t.Cleanup(func() { childExitTimeout, childTermTimeout, childKillTimeout = exit, term, kill })
}

func assertNotRecreated(t *testing.T, dir string) {
	t.Helper()
	for range 8 {
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			t.Fatalf("profile %s exists after removal: %v", dir, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestRemoveKillsChildrenThatIgnoreSIGTERM(t *testing.T) {
	privateRuntime(t)
	shortTimeouts(t)
	p, err := isolateProfile(func(err error) { t.Error(err) })
	if err != nil {
		t.Fatal(err)
	}
	stubborn := exec.Command("sh", "-c", "trap '' TERM; while :; do mkdir -p \"$0/teimoso\"; sleep 0.02; done", p.dir)
	startGroup(t, stubborn)
	time.Sleep(100 * time.Millisecond)
	if err := p.remove(); err != nil {
		t.Fatal(err)
	}
	if err := stubborn.Process.Signal(syscall.Signal(0)); err == nil {
		t.Fatal("a child that ignores SIGTERM is still alive after remove")
	}
	assertNotRecreated(t, p.dir)
}

func TestRemoveReachesOrphanedGrandchildren(t *testing.T) {
	privateRuntime(t)
	shortTimeouts(t)
	p, err := isolateProfile(func(err error) { t.Error(err) })
	if err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	parent := exec.Command("sh", "-c", "(trap '' TERM; while :; do mkdir -p \"$0/neto\"; sleep 0.02; done) & echo $!", p.dir)
	parent.Stdout = w
	startGroup(t, parent)
	if err := parent.Wait(); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	line, err := bufio.NewReader(r).ReadString('\n')
	_ = r.Close()
	if err != nil {
		t.Fatal(err)
	}
	grandchild, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if !slices.Contains(liveDescendants(), grandchild) {
		t.Fatalf("orphaned grandchild %d was not reparented to the app: %v", grandchild, liveDescendants())
	}
	if err := p.remove(); err != nil {
		t.Fatal(err)
	}
	if alive(grandchild) {
		if z, _ := zombie(strconv.Itoa(grandchild)); !z {
			t.Fatalf("orphaned grandchild %d survived remove", grandchild)
		}
	}
	assertNotRecreated(t, p.dir)
}

func TestRemoveReportsWhenTheProfileCannotBeDeleted(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Fatal("run as a regular user: root ignores the permission this test relies on")
	}
	base := privateRuntime(t)
	p, err := isolateProfile(func(err error) { t.Error(err) })
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(base, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(base, 0o700) })
	err = p.remove()
	if err == nil || !strings.Contains(err.Error(), p.dir) || !strings.Contains(err.Error(), "proxima abertura") {
		t.Fatalf("a failed removal must be reported with the path and the retry: %v", err)
	}
	if _, statErr := os.Lstat(p.dir); statErr != nil {
		t.Fatalf("profile vanished although removal reported failure: %v", statErr)
	}
}

func TestSweepReportsFailuresAndRetriesOnTheNextLaunch(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Fatal("run as a regular user: root ignores the permission this test relies on")
	}
	base := privateRuntime(t)
	stale := filepath.Join(base, profilePrefix+strconv.Itoa(deadPID(t))+"-1")
	if err := os.MkdirAll(filepath.Join(stale, "data", "travado"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, "data", "travado", "x"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(stale, "data", "travado"), 0o500); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(base, 0o500); err != nil {
		t.Fatal(err)
	}
	var reported []error
	if _, err := isolateProfile(func(err error) { reported = append(reported, err) }); err == nil {
		t.Fatal("a read-only runtime dir cannot hold a new profile")
	}
	if len(reported) != 1 || !strings.Contains(reported[0].Error(), stale) {
		t.Fatalf("the failed sweep was not reported: %v", reported)
	}
	if err := os.Chmod(base, 0o700); err != nil {
		t.Fatal(err)
	}
	reported = nil
	p, err := isolateProfile(func(err error) { reported = append(reported, err) })
	if err != nil {
		t.Fatal(err)
	}
	if len(reported) != 0 {
		t.Fatalf("retry reported %v", reported)
	}
	if _, err := os.Lstat(stale); !os.IsNotExist(err) {
		t.Fatalf("the next launch did not delete the stale profile, read-only subdir included: %v", err)
	}
	if err := p.remove(); err != nil {
		t.Fatal(err)
	}
}

const crashHelperEnv = "LAZYKUBE_PROFILE_CRASH_HELPER"

func TestProfileCrashHelper(t *testing.T) {
	if os.Getenv(crashHelperEnv) != "1" {
		t.Skip("helper process for TestCrashedRunIsDeletedOnTheNextLaunch")
	}
	p, err := isolateProfile(func(error) {})
	if err != nil {
		os.Exit(3)
	}
	_ = os.WriteFile(filepath.Join(p.dir, "data", "sentinela"), []byte("SENTINELA"), 0o600)
	_, _ = os.Stdout.WriteString("PROFILE " + p.dir + "\n")
	time.Sleep(time.Minute)
	os.Exit(4)
}

func TestCrashedRunIsDeletedOnTheNextLaunch(t *testing.T) {
	base := privateRuntime(t)
	helper := exec.Command(os.Args[0], "-test.run=^TestProfileCrashHelper$", "-test.count=1")
	helper.Env = append(os.Environ(), crashHelperEnv+"=1")
	out, err := helper.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	startGroup(t, helper)
	var dir string
	sc := bufio.NewScanner(out)
	for sc.Scan() {
		if d, ok := strings.CutPrefix(sc.Text(), "PROFILE "); ok {
			dir = d
			break
		}
	}
	if err := helper.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = helper.Wait()
	if filepath.Dir(dir) != base {
		t.Fatalf("helper profile %q not under %s", dir, base)
	}
	if _, err := os.Stat(filepath.Join(dir, "data", "sentinela")); err != nil {
		t.Fatalf("a killed run leaves its profile for the next launch to delete: %v", err)
	}
	p, err := isolateProfile(func(err error) { t.Error(err) })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("the next launch kept the profile of a crashed run: %v", err)
	}
	if err := p.remove(); err != nil {
		t.Fatal(err)
	}
}
