//go:build e2e && linux

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	netwatchChildEnv = "LAZYKUBE_NETWATCH_CHILD"
	netwatchBreakEnv = "LAZYKUBE_NETWATCH_BREAK"
	x32SyscallBit    = 0x40000000
)

var watchedSyscalls = map[uint32]string{
	unix.SYS_SOCKET:         "socket",
	unix.SYS_SOCKETPAIR:     "socketpair",
	unix.SYS_BIND:           "bind",
	unix.SYS_LISTEN:         "listen",
	unix.SYS_CONNECT:        "connect",
	unix.SYS_ACCEPT:         "accept",
	unix.SYS_ACCEPT4:        "accept4",
	unix.SYS_IO_URING_SETUP: "io_uring_setup",
	unix.SYS_SENDTO:         "sendto",
}

const (
	seccompDataArg4Lo = 16 + 8*4
	seccompDataArg4Hi = seccompDataArg4Lo + 4
)

type seccompNotif struct {
	ID    uint64
	Pid   uint32
	Flags uint32
	Nr    int32
	Arch  uint32
	IP    uint64
	Args  [6]uint64
}

type seccompResp struct {
	ID    uint64
	Val   int64
	Error int32
	Flags uint32
}

type netEvent struct {
	Pid     int
	Comm    string
	Call    string
	Family  int
	Detail  string
	Problem string
}

func (e netEvent) String() string {
	s := fmt.Sprintf("%d %s %s family=%d %s", e.Pid, e.Comm, e.Call, e.Family, e.Detail)
	if e.Problem != "" {
		s += " VIOLACAO: " + e.Problem
	}
	return s
}

func seccompProgram() []unix.SockFilter {
	nrs := make([]uint32, 0, len(watchedSyscalls))
	for nr := range watchedSyscalls {
		if nr != unix.SYS_SENDTO {
			nrs = append(nrs, nr)
		}
	}
	slices.Sort(nrs)
	n := len(nrs)
	sendto, allow, notify := 7+n, 11+n, 12+n
	jump := func(from, to int) uint8 { return uint8(to - from - 1) }
	prog := []unix.SockFilter{
		{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: 4},
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, Jt: 1, K: unix.AUDIT_ARCH_X86_64},
		{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_KILL_PROCESS},
		{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: 0},
		{Code: unix.BPF_JMP | unix.BPF_JGE | unix.BPF_K, Jt: jump(4, notify), K: x32SyscallBit},
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, Jt: jump(5, sendto), K: unix.SYS_SENDTO},
	}
	for i, nr := range nrs {
		prog = append(prog, unix.SockFilter{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, Jt: jump(6+i, notify), K: nr})
	}
	return append(prog,
		unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ALLOW},
		unix.SockFilter{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: seccompDataArg4Lo},
		unix.SockFilter{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, Jf: jump(8+n, notify), K: 0},
		unix.SockFilter{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: seccompDataArg4Hi},
		unix.SockFilter{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, Jt: jump(10+n, allow), Jf: jump(10+n, notify), K: 0},
		unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ALLOW},
		unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_USER_NOTIF},
	)
}

func netwatchChild() {
	runtime.LockOSThread()
	if os.Getenv(netwatchBreakEnv) == "1" {
		os.Exit(97)
	}
	if len(os.Args) < 2 {
		os.Exit(96)
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		os.Exit(95)
	}
	prog := seccompProgram()
	fprog := unix.SockFprog{Len: uint16(len(prog)), Filter: &prog[0]}
	fd, _, errno := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, unix.SECCOMP_FILTER_FLAG_NEW_LISTENER, uintptr(unsafe.Pointer(&fprog)))
	if errno != 0 {
		_ = unix.Sendmsg(3, []byte{byte(errno)}, nil, nil, 0)
		os.Exit(94)
	}
	if err := unix.Sendmsg(3, []byte{1}, unix.UnixRights(int(fd)), nil, 0); err != nil {
		os.Exit(93)
	}
	ack := make([]byte, 1)
	if n, err := unix.Read(3, ack); err != nil || n != 1 {
		os.Exit(92)
	}
	_ = unix.Close(int(fd))
	_ = unix.Close(3)
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, netwatchChildEnv+"=") {
			env = append(env, kv)
		}
	}
	_ = unix.Exec(os.Args[1], os.Args[1:], env)
	os.Exit(91)
}

type watched struct {
	Cmd    *exec.Cmd
	Mode   string
	mu     sync.Mutex
	events []netEvent
	traced map[int]string
	done   chan struct{}
	err    error
}

func (w *watched) record(ev netEvent) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if ev.Call == "traced" {
		w.traced[ev.Pid] = ev.Comm
		return
	}
	w.events = append(w.events, ev)
}

func (w *watched) Traced() map[int]string {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := map[int]string{}
	for k, v := range w.traced {
		out[k] = v
	}
	return out
}

func (w *watched) Events() []netEvent {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]netEvent(nil), w.events...)
}

func (w *watched) Violations() []netEvent {
	var out []netEvent
	for _, e := range w.Events() {
		if e.Problem != "" {
			out = append(out, e)
		}
	}
	return out
}

func (w *watched) Wait(timeout time.Duration) error {
	select {
	case <-w.done:
		return w.err
	case <-time.After(timeout):
		return errors.New("a arvore de processos observada nao terminou")
	}
}

var (
	probeOnce sync.Once
	probeErr  error
)

func seccompListenerProbe() {
	runtime.LockOSThread()
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		os.Exit(1)
	}
	allow := []unix.SockFilter{{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ALLOW}}
	fprog := unix.SockFprog{Len: 1, Filter: &allow[0]}
	if _, _, errno := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, unix.SECCOMP_FILTER_FLAG_NEW_LISTENER, uintptr(unsafe.Pointer(&fprog))); errno != 0 {
		os.Exit(int(errno))
	}
	os.Exit(0)
}

func seccompListenerAvailable() error {
	probeOnce.Do(func() {
		self, err := os.Executable()
		if err != nil {
			probeErr = err
			return
		}
		cmd := exec.Command(self)
		cmd.Env = append(os.Environ(), netwatchChildEnv+"=probe")
		if err := cmd.Run(); err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) && exit.ExitCode() > 1 {
				probeErr = unix.Errno(exit.ExitCode())
				return
			}
			probeErr = err
		}
	})
	return probeErr
}

func startWatched(cmd *exec.Cmd) (*watched, error) {
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	err := seccompListenerAvailable()
	if err == nil || os.Getenv("LAZYKUBE_NETWATCH_REQUIRE") == "seccomp" || !errors.Is(err, unix.EBUSY) {
		return startSeccomp(cmd)
	}
	return startPtrace(cmd)
}

func startPtrace(cmd *exec.Cmd) (*watched, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	r, wr, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	target := cmd.Path
	cmd.Path = self
	cmd.Args = append([]string{self, target}, cmd.Args[1:]...)
	cmd.Env = append(cmd.Env, netwatchChildEnv+"=ptrace")
	cmd.ExtraFiles = []*os.File{wr}
	if err := cmd.Start(); err != nil {
		_ = r.Close()
		_ = wr.Close()
		return nil, err
	}
	_ = wr.Close()
	w := &watched{Cmd: cmd, Mode: "ptrace", traced: map[int]string{}, done: make(chan struct{})}
	attached := make(chan struct{})
	var once sync.Once
	go func() {
		defer close(w.done)
		defer once.Do(func() {})
		dec := json.NewDecoder(r)
		for {
			var ev netEvent
			if err := dec.Decode(&ev); err != nil {
				break
			}
			w.record(ev)
			if ev.Call == "traced" {
				once.Do(func() { close(attached) })
			}
		}
		_ = r.Close()
		if err := cmd.Wait(); err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				w.err = err
			}
		}
	}()
	select {
	case <-attached:
		return w, nil
	case <-w.done:
		return nil, fmt.Errorf("instrumentacao seccomp nao instalada e ptrace nao anexou ao processo: %v", w.err)
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		return nil, errors.New("instrumentacao ptrace nao anexou em 10s")
	}
}

func startSeccomp(cmd *exec.Cmd) (*watched, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	parent := pair[0]
	child := os.NewFile(uintptr(pair[1]), "netwatch")
	target := cmd.Path
	cmd.Path = self
	cmd.Args = append([]string{self, target}, cmd.Args[1:]...)
	cmd.Env = append(cmd.Env, netwatchChildEnv+"=1")
	cmd.ExtraFiles = []*os.File{child}
	if err := cmd.Start(); err != nil {
		_ = unix.Close(parent)
		_ = child.Close()
		return nil, err
	}
	_ = child.Close()
	tv := unix.Timeval{Sec: 10}
	_ = unix.SetsockoptTimeval(parent, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &tv)
	buf := make([]byte, 1)
	oob := make([]byte, unix.CmsgSpace(4))
	n, oobn, _, _, err := unix.Recvmsg(parent, buf, oob, 0)
	if err == nil && n == 1 && oobn == 0 {
		_ = cmd.Wait()
		_ = unix.Close(parent)
		return nil, fmt.Errorf("instrumentacao seccomp nao instalada: seccomp(NEW_LISTENER) falhou (EBUSY indica outro supervisor seccomp ja ativo, como o sandbox do agente): %w", unix.Errno(buf[0]))
	}
	if err != nil || oobn == 0 {
		_ = cmd.Process.Kill()
		waitErr := cmd.Wait()
		_ = unix.Close(parent)
		return nil, fmt.Errorf("instrumentacao seccomp nao instalada (filho saiu ou nao enviou o descritor): %v, filho: %v", err, waitErr)
	}
	scms, err := unix.ParseSocketControlMessage(oob[:oobn])
	if err != nil || len(scms) != 1 {
		_ = cmd.Process.Kill()
		return nil, fmt.Errorf("mensagem de controle invalida: %v", err)
	}
	fds, err := unix.ParseUnixRights(&scms[0])
	if err != nil || len(fds) != 1 {
		_ = cmd.Process.Kill()
		return nil, fmt.Errorf("descritor seccomp ausente: %v", err)
	}
	w := &watched{Cmd: cmd, Mode: "seccomp", traced: map[int]string{}, done: make(chan struct{})}
	listener := fds[0]
	ready := make(chan struct{})
	go func() {
		defer close(w.done)
		defer func() { _ = unix.Close(listener) }()
		close(ready)
		w.err = w.supervise(listener)
		if err := cmd.Wait(); err != nil && w.err == nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				w.err = err
			}
		}
	}()
	<-ready
	if _, err := unix.Write(parent, []byte{1}); err != nil {
		_ = cmd.Process.Kill()
		return nil, err
	}
	_ = unix.Close(parent)
	return w, nil
}

func (w *watched) supervise(listener int) error {
	for {
		fds := []unix.PollFd{{Fd: int32(listener), Events: unix.POLLIN}}
		if _, err := unix.Poll(fds, 250); err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return err
		}
		if fds[0].Revents&unix.POLLIN == 0 {
			if fds[0].Revents&(unix.POLLHUP|unix.POLLERR) != 0 {
				return nil
			}
			continue
		}
		var req seccompNotif
		if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(listener), unix.SECCOMP_IOCTL_NOTIF_RECV, uintptr(unsafe.Pointer(&req))); errno != 0 {
			if errno == unix.ENOENT || errno == unix.EINTR {
				continue
			}
			return fmt.Errorf("SECCOMP_IOCTL_NOTIF_RECV: %w", errno)
		}
		w.record(describe(req))
		resp := seccompResp{ID: req.ID, Flags: unix.SECCOMP_USER_NOTIF_FLAG_CONTINUE}
		if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(listener), unix.SECCOMP_IOCTL_NOTIF_SEND, uintptr(unsafe.Pointer(&resp))); errno != 0 && errno != unix.ENOENT {
			return fmt.Errorf("SECCOMP_IOCTL_NOTIF_SEND: %w", errno)
		}
	}
}

func readTarget(pid int, addr uint64, n int) ([]byte, error) {
	f, err := os.Open("/proc/" + strconv.Itoa(pid) + "/mem")
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, n)
	if _, err := f.ReadAt(buf, int64(addr)); err != nil {
		return nil, err
	}
	return buf, nil
}

func localFamily(f int) bool {
	return f == unix.AF_UNIX || f == unix.AF_NETLINK
}

func describe(req seccompNotif) netEvent {
	pid := int(req.Pid)
	comm, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
	ev := netEvent{Pid: pid, Comm: strings.TrimSpace(string(comm)), Family: -1}
	nr := uint32(req.Nr)
	if nr&x32SyscallBit != 0 {
		ev.Call = "x32:" + strconv.Itoa(int(req.Nr))
		ev.Problem = "syscall x32"
		return ev
	}
	ev.Call = watchedSyscalls[nr]
	switch nr {
	case unix.SYS_SOCKET, unix.SYS_SOCKETPAIR:
		ev.Family = int(req.Args[0])
		ev.Detail = fmt.Sprintf("type=%d proto=%d", req.Args[1]&0xf, req.Args[2])
		if !localFamily(ev.Family) || (nr == unix.SYS_SOCKETPAIR && ev.Family != unix.AF_UNIX) {
			ev.Problem = "socket fora de AF_UNIX/AF_NETLINK"
		}
	case unix.SYS_BIND, unix.SYS_CONNECT, unix.SYS_SENDTO:
		addr, size := req.Args[1], int(req.Args[2])
		if nr == unix.SYS_SENDTO {
			addr, size = req.Args[4], int(req.Args[5])
		}
		if size < 2 {
			ev.Detail = "endereco curto"
			break
		}
		raw, err := readTarget(pid, addr, min(size, 2+108))
		if err != nil {
			ev.Detail = "endereco ilegivel: " + err.Error()
			break
		}
		ev.Family = int(raw[0]) | int(raw[1])<<8
		if ev.Family == unix.AF_UNIX && len(raw) > 2 {
			p := raw[2:]
			if p[0] == 0 {
				ev.Detail = "abstrato @" + strings.TrimRight(string(p[1:]), "\x00")
			} else {
				ev.Detail = strings.TrimRight(strings.SplitN(string(p), "\x00", 2)[0], "\x00")
			}
		}
		if !localFamily(ev.Family) && ev.Family != unix.AF_UNSPEC {
			ev.Problem = ev.Call + " fora de AF_UNIX/AF_NETLINK"
		}
	case unix.SYS_LISTEN:
		ev.Detail = fmt.Sprintf("fd=%d", req.Args[0])
		ev.Problem = "listen"
	case unix.SYS_ACCEPT, unix.SYS_ACCEPT4:
		ev.Problem = "accept"
	case unix.SYS_IO_URING_SETUP:
		ev.Problem = "io_uring pode criar socket fora do filtro"
	}
	return ev
}

func seccompFilters(pid int) int {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return -1
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "Seccomp_filters:"); ok {
			n, _ := strconv.Atoi(strings.TrimSpace(v))
			return n
		}
	}
	return -1
}
