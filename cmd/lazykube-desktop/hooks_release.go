//go:build !(e2e && linux && cgo && gtk3)

package main

import "github.com/wailsapp/wails/v3/pkg/application"

func extraServices() []application.Service {
	return nil
}

func testBuildArmed() error {
	return nil
}

func beforeGuard() error {
	return nil
}

func guardInstalled() {}

func profileReady(string) {}

func runtimeReadySeen() {}

func afterReady(*application.App, *application.WebviewWindow) {}
