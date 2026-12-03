//go:build e2e && linux

package main

import (
	"encoding/binary"
	"testing"

	"golang.org/x/sys/unix"
)

func runSeccomp(t *testing.T, prog []unix.SockFilter, arch, nr uint32, args [6]uint64) uint32 {
	t.Helper()
	data := make([]byte, 64)
	binary.LittleEndian.PutUint32(data[0:], nr)
	binary.LittleEndian.PutUint32(data[4:], arch)
	for i, a := range args {
		binary.LittleEndian.PutUint64(data[16+8*i:], a)
	}
	var acc uint32
	for pc := 0; pc < len(prog); pc++ {
		ins := prog[pc]
		switch ins.Code {
		case unix.BPF_LD | unix.BPF_W | unix.BPF_ABS:
			if int(ins.K)+4 > len(data) {
				t.Fatalf("pc %d loads past seccomp_data: %d", pc, ins.K)
			}
			acc = binary.LittleEndian.Uint32(data[ins.K:])
		case unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K:
			if acc == ins.K {
				pc += int(ins.Jt)
			} else {
				pc += int(ins.Jf)
			}
		case unix.BPF_JMP | unix.BPF_JGE | unix.BPF_K:
			if acc >= ins.K {
				pc += int(ins.Jt)
			} else {
				pc += int(ins.Jf)
			}
		case unix.BPF_RET | unix.BPF_K:
			return ins.K
		default:
			t.Fatalf("pc %d: unexpected instruction %#x", pc, ins.Code)
		}
	}
	t.Fatal("program fell off the end")
	return 0
}

func TestSeccompProgramNotifiesExactlyTheWatchedCalls(t *testing.T) {
	prog := seccompProgram()
	notify, allow := uint32(unix.SECCOMP_RET_USER_NOTIF), uint32(unix.SECCOMP_RET_ALLOW)
	x86 := uint32(unix.AUDIT_ARCH_X86_64)
	for nr := range watchedSyscalls {
		if nr == unix.SYS_SENDTO {
			continue
		}
		if got := runSeccomp(t, prog, x86, nr, [6]uint64{}); got != notify {
			t.Errorf("%s: %#x, want notify", watchedSyscalls[nr], got)
		}
	}
	cases := []struct {
		name string
		arch uint32
		nr   uint32
		args [6]uint64
		want uint32
	}{
		{"sendto sem endereco", x86, unix.SYS_SENDTO, [6]uint64{}, allow},
		{"sendto com endereco baixo", x86, unix.SYS_SENDTO, [6]uint64{4: 0x7ffd_0000_1000}, notify},
		{"sendto com endereco so na parte alta", x86, unix.SYS_SENDTO, [6]uint64{4: 1 << 32}, notify},
		{"sendto com endereco so na parte baixa", x86, unix.SYS_SENDTO, [6]uint64{4: 8}, notify},
		{"sendto com tamanho mas sem endereco", x86, unix.SYS_SENDTO, [6]uint64{5: 16}, allow},
		{"read", x86, unix.SYS_READ, [6]uint64{}, allow},
		{"sendmsg", x86, unix.SYS_SENDMSG, [6]uint64{}, allow},
		{"recvmsg", x86, unix.SYS_RECVMSG, [6]uint64{}, allow},
		{"x32 socket", x86, x32SyscallBit | unix.SYS_SOCKET, [6]uint64{}, notify},
		{"x32 read", x86, x32SyscallBit | unix.SYS_READ, [6]uint64{}, notify},
		{"outra arquitetura", unix.AUDIT_ARCH_I386, unix.SYS_READ, [6]uint64{}, unix.SECCOMP_RET_KILL_PROCESS},
	}
	for _, c := range cases {
		if got := runSeccomp(t, prog, c.arch, c.nr, c.args); got != c.want {
			t.Errorf("%s: %#x, want %#x", c.name, got, c.want)
		}
	}
}
