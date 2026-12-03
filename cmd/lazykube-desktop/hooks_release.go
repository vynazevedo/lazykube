//go:build !e2e

package main

import "github.com/wailsapp/wails/v3/pkg/application"

func extraServices() []application.Service {
	return nil
}

func afterReady(*application.App, *application.WebviewWindow) {}
