//go:build linux

package main

import (
	"sync"
	"sync/atomic"
	"testing"
)

func TestMessageGateLetsOneRuntimeReadyThroughPerCommittedDocument(t *testing.T) {
	var g messageGate
	if g.allow(runtimeReadyMessage) {
		t.Fatal("runtime:ready before any committed document must not reach Wails")
	}
	g.documentCommitted()
	if !g.allow(runtimeReadyMessage) {
		t.Fatal("the first runtime:ready of a committed document must reach Wails")
	}
	for _, m := range []string{runtimeReadyMessage, runtimeReadyMessage} {
		if g.allow(m) {
			t.Fatal("a repeated runtime:ready of the same document reached Wails")
		}
	}
	for _, m := range []string{"wails:drag", "wails:resize:se", "wails:non-client-region:{}", "nao-wails", ""} {
		if !g.allow(m) {
			t.Fatalf("%q is not a runtime:ready and keeps going to Wails", m)
		}
	}
	g.documentCommitted()
	if !g.allow(runtimeReadyMessage) {
		t.Fatal("a new committed document gets its own runtime:ready")
	}
}

func TestMessageGateConcurrentBurstPassesExactlyOne(t *testing.T) {
	var g messageGate
	g.documentCommitted()
	var passed atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if g.allow(runtimeReadyMessage) {
				passed.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if n := passed.Load(); n != 1 {
		t.Fatalf("a concurrent burst of runtime:ready let %d through, want exactly 1", n)
	}
}
