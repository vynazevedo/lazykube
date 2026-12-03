//go:build linux

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const profilePrefix = "lazykube-desktop-"

var (
	childExitTimeout = 2 * time.Second
	childTermTimeout = time.Second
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

func removeTree(dir string) error {
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(path, 0o700)
		}
		return nil
	})
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s ainda existe depois da remocao: %v", dir, err)
	}
	return nil
}

func sweepStale(base string) error {
	entries, err := os.ReadDir(base)
	if err != nil {
		return fmt.Errorf("perfis antigos em %s nao verificados: %w", base, err)
	}
	var errs []error
	for _, e := range entries {
		pid, ok := profileOwner(e.Name())
		if !ok || pid == os.Getpid() || alive(pid) {
			continue
		}
		dir := filepath.Join(base, e.Name())
		if !privateBase(dir) {
			continue
		}
		if err := removeTree(dir); err != nil {
			errs = append(errs, fmt.Errorf("perfil antigo %s nao apagado: %w", dir, err))
		}
	}
	return errors.Join(errs...)
}

func isolateProfile(report func(error)) (*profile, error) {
	base := profileBase()
	if err := sweepStale(base); err != nil {
		report(err)
	}
	if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		return nil, fmt.Errorf("descendentes do WebKit nao ficariam sob controle: %w", err)
	}
	dir, err := os.MkdirTemp(base, profilePrefix+strconv.Itoa(os.Getpid())+"-")
	if err != nil {
		return nil, err
	}
	p := &profile{dir: dir}
	for env, sub := range map[string]string{"XDG_DATA_HOME": "data", "XDG_CACHE_HOME": "cache"} {
		path := filepath.Join(dir, sub)
		if err := os.Mkdir(path, 0o700); err != nil {
			return nil, errors.Join(err, p.remove())
		}
		if err := os.Setenv(env, path); err != nil {
			return nil, errors.Join(err, p.remove())
		}
	}
	return p, nil
}

func zombie(pid string) (bool, bool) {
	stat, err := os.ReadFile("/proc/" + pid + "/stat")
	if err != nil {
		return false, false
	}
	i := strings.LastIndexByte(string(stat), ')')
	return i >= 0 && i+2 < len(stat) && stat[i+2] == 'Z', true
}

func childrenOf(pid string) []string {
	tasks, _ := filepath.Glob("/proc/" + pid + "/task/*/children")
	var out []string
	for _, task := range tasks {
		b, _ := os.ReadFile(task)
		out = append(out, strings.Fields(string(b))...)
	}
	return out
}

func liveDescendants() []int {
	var out []int
	seen := map[string]bool{}
	queue := childrenOf("self")
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		if seen[pid] {
			continue
		}
		seen[pid] = true
		z, ok := zombie(pid)
		if !ok {
			continue
		}
		queue = append(queue, childrenOf(pid)...)
		if z {
			if n, err := strconv.Atoi(pid); err == nil {
				var ws unix.WaitStatus
				_, _ = unix.Wait4(n, &ws, unix.WNOHANG, nil)
			}
			continue
		}
		if n, err := strconv.Atoi(pid); err == nil {
			out = append(out, n)
		}
	}
	return out
}

func waitDescendants(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for len(liveDescendants()) > 0 {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(25 * time.Millisecond)
	}
	return true
}

func signalDescendants(sig syscall.Signal) {
	for _, pid := range liveDescendants() {
		_ = syscall.Kill(pid, sig)
	}
}

func (p *profile) remove() error {
	if !waitDescendants(childExitTimeout) {
		signalDescendants(syscall.SIGTERM)
		if !waitDescendants(childTermTimeout) {
			signalDescendants(syscall.SIGKILL)
			if !waitDescendants(childKillTimeout) {
				return fmt.Errorf("perfil %s nao apagado: processos filhos %v nao terminaram; sera apagado na proxima abertura", p.dir, liveDescendants())
			}
		}
	}
	if err := removeTree(p.dir); err != nil {
		return fmt.Errorf("perfil %s nao apagado, sera apagado na proxima abertura: %w", p.dir, err)
	}
	return nil
}
