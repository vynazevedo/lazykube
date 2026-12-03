//go:build linux

package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestMessageGateLetsOneRuntimeReadyThroughForTheWholeWindowLife(t *testing.T) {
	var g messageGate
	if !g.allow(runtimeReadyMessage) {
		t.Fatal("the first runtime:ready of the window must reach Wails")
	}
	for range 3 {
		if g.allow(runtimeReadyMessage) {
			t.Fatal("a later runtime:ready, from the same or a reloaded document, reached Wails")
		}
	}
	for _, m := range []string{"wails:drag", "wails:resize:se", "wails:non-client-region:{}", "nao-wails", ""} {
		if !g.allow(m) {
			t.Fatalf("%q is not a runtime:ready and keeps going to Wails", m)
		}
	}
}

func TestMessageGateConcurrentBurstPassesExactlyOne(t *testing.T) {
	var g messageGate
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

const wailsReadyScenario = "LAZYKUBE_WAILS_READY_SCENARIO"

func TestWailsReadyScenarioHelper(t *testing.T) {
	scenario := os.Getenv(wailsReadyScenario)
	if scenario == "" {
		t.Skip("run only as a subprocess")
	}
	var w application.WebviewWindow
	switch scenario {
	case "gated":
		var g messageGate
		var wg sync.WaitGroup
		start := make(chan struct{})
		admitted := 0
		for range 4 {
			for range 2 {
				if !g.allow(runtimeReadyMessage) {
					continue
				}
				admitted++
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					w.HandleMessage(runtimeReadyMessage)
				}()
			}
		}
		close(start)
		wg.Wait()
		if admitted != 1 {
			t.Fatalf("four documents with two runtime:ready each admitted %d into Wails, want 1", admitted)
		}
	case "serial":
		w.HandleMessage(runtimeReadyMessage)
		w.HandleMessage(runtimeReadyMessage)
	default:
		t.Fatalf("unknown scenario %q", scenario)
	}
}

func runWailsReadyScenario(t *testing.T, scenario string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWailsReadyScenarioHelper$", "-test.count=1", "-test.v")
	cmd.Env = append(os.Environ(), wailsReadyScenario+"="+scenario)
	out, err := cmd.CombinedOutput()
	if err != nil || bytes.Contains(out, []byte("DATA RACE")) || !bytes.Contains(out, []byte("--- PASS: TestWailsReadyScenarioHelper")) {
		t.Fatalf("scenario %s with the real Wails HandleMessage: %v\n%s", scenario, err, out)
	}
}

func TestAdmittedRuntimeReadiesNeverRunConcurrentlyInWails(t *testing.T) {
	runWailsReadyScenario(t, "gated")
}

func TestSerialRuntimeReadiesInWailsAreNotARace(t *testing.T) {
	runWailsReadyScenario(t, "serial")
}
