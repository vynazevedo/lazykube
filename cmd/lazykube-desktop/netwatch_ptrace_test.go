//go:build e2e && linux

package main

import (
	"encoding/json"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const ptraceOptions = unix.PTRACE_O_TRACESYSGOOD | unix.PTRACE_O_TRACEFORK | unix.PTRACE_O_TRACEVFORK |
	unix.PTRACE_O_TRACECLONE | unix.PTRACE_O_TRACEEXEC | unix.PTRACE_O_EXITKILL

func comm(pid int) string {
	b, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
	return strings.TrimSpace(string(b))
}

func ptraceChild() {
	runtime.LockOSThread()
	if os.Getenv(netwatchBreakEnv) == "1" {
		os.Exit(97)
	}
	out := json.NewEncoder(os.NewFile(3, "netwatch-events"))
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, netwatchChildEnv+"=") {
			env = append(env, kv)
		}
	}
	if len(os.Args) < 2 {
		os.Exit(96)
	}
	pid, err := syscall.ForkExec(os.Args[1], os.Args[1:], &syscall.ProcAttr{Env: env, Files: []uintptr{0, 1, 2}, Sys: &syscall.SysProcAttr{Ptrace: true}})
	if err != nil {
		os.Exit(90)
	}
	relay := make(chan os.Signal, 4)
	signal.Notify(relay, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		for sig := range relay {
			_ = syscall.Kill(pid, sig.(syscall.Signal))
		}
	}()
	var ws unix.WaitStatus
	if _, err := unix.Wait4(pid, &ws, unix.WALL, nil); err != nil || !ws.Stopped() {
		os.Exit(89)
	}
	if err := unix.PtraceSetOptions(pid, ptraceOptions); err != nil {
		os.Exit(88)
	}
	_ = out.Encode(netEvent{Pid: pid, Comm: comm(pid), Call: "traced", Family: -1})
	inSyscall := map[int]bool{}
	known := map[int]bool{pid: true}
	exitCode := 0
	_ = unix.PtraceSyscall(pid, 0)
	for len(known) > 0 {
		tid, err := unix.Wait4(-1, &ws, unix.WALL, nil)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			break
		}
		if ws.Exited() || ws.Signaled() {
			if tid == pid {
				if ws.Exited() {
					exitCode = ws.ExitStatus()
				} else {
					exitCode = 128 + int(ws.Signal())
				}
			}
			delete(known, tid)
			delete(inSyscall, tid)
			continue
		}
		if !ws.Stopped() {
			continue
		}
		inject := 0
		sig := ws.StopSignal()
		switch {
		case sig == syscall.SIGTRAP|0x80:
			if !inSyscall[tid] {
				var regs unix.PtraceRegs
				if unix.PtraceGetRegs(tid, &regs) == nil {
					nr := uint32(regs.Orig_rax)
					if _, watched := watchedSyscalls[nr]; (watched && (nr != unix.SYS_SENDTO || regs.R8 != 0)) || nr&x32SyscallBit != 0 {
						ev := describe(seccompNotif{Pid: uint32(tid), Nr: int32(nr), Args: [6]uint64{regs.Rdi, regs.Rsi, regs.Rdx, regs.R10, regs.R8, regs.R9}})
						_ = out.Encode(ev)
					}
				}
			}
			inSyscall[tid] = !inSyscall[tid]
		case sig == syscall.SIGTRAP && ws.TrapCause() == unix.PTRACE_EVENT_EXEC:
			_ = out.Encode(netEvent{Pid: tid, Comm: comm(tid), Call: "traced", Family: -1})
		case sig == syscall.SIGTRAP && ws.TrapCause() > 0:
			if msg, err := unix.PtraceGetEventMsg(tid); err == nil {
				known[int(msg)] = true
			}
		case sig == syscall.SIGSTOP && !seenStop(tid):
		default:
			inject = int(sig)
		}
		known[tid] = true
		_ = unix.PtraceSyscall(tid, inject)
	}
	os.Exit(exitCode)
}

var firstStop = map[int]bool{}

func seenStop(tid int) bool {
	if firstStop[tid] {
		return true
	}
	firstStop[tid] = true
	return false
}
