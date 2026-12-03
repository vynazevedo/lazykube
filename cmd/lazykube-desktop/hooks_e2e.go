//go:build e2e

package main

import (
	_ "embed"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

//go:embed e2e_probe.js
var probeJS string

func extraServices() []application.Service {
	return nil
}

func afterReady(app *application.App, win *application.WebviewWindow) {
	report := func(uri string) {
		_, _ = fmt.Fprintln(os.Stdout, "E2E-BLOCKED", uri)
		if strings.Contains(uri, "/e2e-report") {
			go func() {
				time.Sleep(300 * time.Millisecond)
				app.Quit()
			}()
		}
	}
	blockedNavigation.Store(&report)
	go func() {
		time.Sleep(1500 * time.Millisecond)
		win.ExecJS(probeJS)
	}()
}
