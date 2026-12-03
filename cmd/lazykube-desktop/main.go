package main

import (
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/vynazevedo/lazykube/internal/desktop"
)

var version = "dev"

//go:embed frontend
var frontend embed.FS

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "lazykube-desktop:", err)
		os.Exit(1)
	}
}

func denyAll() map[application.PermissionType]application.Permission {
	return map[application.PermissionType]application.Permission{
		application.PermissionMicrophone:    application.PermissionDeny,
		application.PermissionCamera:        application.PermissionDeny,
		application.PermissionGeolocation:   application.PermissionDeny,
		application.PermissionNotifications: application.PermissionDeny,
		application.PermissionClipboardRead: application.PermissionDeny,
	}
}

func run() error {
	if err := platformSupported(); err != nil {
		return err
	}
	assets, err := fs.Sub(frontend, "frontend")
	if err != nil {
		return err
	}
	facade := desktop.NewDemoFacade(version, time.Now())
	services := append([]application.Service{application.NewService(facade)}, extraServices()...)
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	app := application.New(application.Options{
		Name:        "lazykube",
		Description: "lazykube desktop, demonstracao somente leitura",
		Services:    services,
		Logger:      quiet,
		LogLevel:    slog.LevelError,
		Assets: application.AssetOptions{
			Handler:        application.BundledAssetFileServer(assets),
			Middleware:     guardMiddleware,
			DisableLogging: true,
		},
		Linux: application.LinuxOptions{ProgramName: "lazykube-desktop"},
	})
	win := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:                       "main",
		Title:                      "lazykube",
		Width:                      1280,
		Height:                     860,
		MinWidth:                   720,
		MinHeight:                  520,
		URL:                        "/",
		BackgroundColour:           application.NewRGB(0x0d, 0x0f, 0x1a),
		DevToolsEnabled:            false,
		OpenInspectorOnStartup:     false,
		DefaultContextMenuDisabled: true,
		EnableFileDrop:             false,
		Permissions:                denyAll(),
	})
	var guarded atomic.Bool
	var guardErr error
	install := func() {
		if guarded.Load() {
			return
		}
		guardErr = application.InvokeSyncWithError(func() error { return installNavigationGuard(win.NativeWindow()) })
		if guardErr != nil {
			app.Quit()
			return
		}
		guarded.Store(true)
	}
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) { install() })
	win.OnWindowEvent(events.Common.WindowRuntimeReady, func(*application.WindowEvent) {
		install()
		if guarded.Load() {
			afterReady(app, win)
		}
	})
	if err := app.Run(); err != nil {
		return err
	}
	if guardErr != nil {
		return errors.Join(errors.New("guarda de navegacao nao instalada"), guardErr)
	}
	return nil
}
