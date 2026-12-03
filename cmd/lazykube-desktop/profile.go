//go:build linux

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	profilePrefix    = "lazykube-desktop-"
	childExitTimeout = 2 * time.Second
	childKillTimeout = time.Second
)

type profile struct {
	dir string
}

func privateBase(dir string) bool {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}

func profileBase() string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); filepath.IsAbs(dir) && privateBase(dir) {
		return dir
	}
	return os.TempDir()
}

func profileOwner(name string) (int, bool) {
	rest, ok := strings.CutPrefix(name, profilePrefix)
	if !ok {
		return 0, false
	}
	pid, _, ok := strings.Cut(rest, "-")
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(pid)
	return n, err == nil && n > 0
}

func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func sweepStale(base string) {
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	for _, e := range entries {
		pid, ok := profileOwner(e.Name())
		if !ok || pid == os.Getpid() || alive(pid) {
			continue
		}
		dir := filepath.Join(base, e.Name())
		if privateBase(dir) {
			_ = os.RemoveAll(dir)
		}
	}
}

func isolateProfile() (*profile, error) {
	base := profileBase()
	sweepStale(base)
	dir, err := os.MkdirTemp(base, profilePrefix+strconv.Itoa(os.Getpid())+"-")
	if err != nil {
		return nil, err
	}
	p := &profile{dir: dir}
	for env, sub := range map[string]string{"XDG_DATA_HOME": "data", "XDG_CACHE_HOME": "cache"} {
		path := filepath.Join(dir, sub)
		if err := os.Mkdir(path, 0o700); err != nil {
			p.remove()
			return nil, err
		}
		if err := os.Setenv(env, path); err != nil {
			p.remove()
			return nil, err
		}
	}
	return p, nil
}

func liveChildren() []int {
	tasks, _ := filepath.Glob("/proc/self/task/*/children")
	var out []int
	for _, task := range tasks {
		b, _ := os.ReadFile(task)
		for _, f := range strings.Fields(string(b)) {
			stat, err := os.ReadFile("/proc/" + f + "/stat")
			if err != nil {
				continue
			}
			if i := strings.LastIndexByte(string(stat), ')'); i >= 0 && i+2 < len(stat) && stat[i+2] == 'Z' {
				continue
			}
			if pid, err := strconv.Atoi(f); err == nil {
				out = append(out, pid)
			}
		}
	}
	return out
}

func waitChildren(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for len(liveChildren()) > 0 {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(25 * time.Millisecond)
	}
	return true
}

func (p *profile) remove() {
	if !waitChildren(childExitTimeout) {
		for _, pid := range liveChildren() {
			_ = syscall.Kill(pid, syscall.SIGTERM)
		}
		waitChildren(childKillTimeout)
	}
	_ = os.RemoveAll(p.dir)
}
