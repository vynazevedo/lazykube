//go:build linux

package main

import (
	"errors"
	"sync/atomic"
)

const runtimeReadyMessage = "wails:runtime:ready"

var errMessageGate = errors.New("canal de mensagens nativas do Wails nao encontrado ou ambiguo")

type messageGate struct {
	readyUsed atomic.Bool
}

func (g *messageGate) allow(msg string) bool {
	if msg == runtimeReadyMessage {
		return g.readyUsed.CompareAndSwap(false, true)
	}
	return true
}

var nativeMessages messageGate
