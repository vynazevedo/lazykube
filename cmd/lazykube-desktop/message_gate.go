//go:build linux

package main

import (
	"errors"
	"sync/atomic"
)

const runtimeReadyMessage = "wails:runtime:ready"

var errMessageGate = errors.New("canal de mensagens nativas do Wails nao encontrado ou ambiguo")

type messageGate struct {
	ready atomic.Bool
}

func (g *messageGate) documentCommitted() {
	g.ready.Store(true)
}

func (g *messageGate) allow(msg string) bool {
	if msg == runtimeReadyMessage {
		return g.ready.CompareAndSwap(true, false)
	}
	return true
}

var nativeMessages messageGate
