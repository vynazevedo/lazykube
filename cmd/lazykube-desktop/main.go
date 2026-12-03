package main

import (
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/vynazevedo/lazykube/internal/desktop"
)

const (
	guardTimeout  = 5 * time.Second
	guardInterval = 20 * time.Millisecond
	startTimeout  = 15 * time.Second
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

func armGuard(win *application.WebviewWindow) error {
	if err := beforeGuard(); err != nil {
		return err
	}
	deadline := time.Now().Add(guardTimeout)
	for {
		err := application.InvokeSyncWithError(func() error { return installNavigationGuard(win.NativeWindow()) })
		if err == nil {
			guardInstalled()
			guardReady.Store(true)
			win.Show()
			win.SetURL("/")
			return nil
		}
		if !errors.Is(err, errGuardPending) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(guardInterval)
	}
}

func warn(err error) {
	_, _ = fmt.Fprintln(os.Stderr, "lazykube-desktop:", err)
}

func run() (err error) {
	if err := platformSupported(); err != nil {
		return err
	}
	if err := testBuildArmed(); err != nil {
		return err
	}
	assets, err := fs.Sub(frontend, "frontend")
	if err != nil {
		return err
	}
	profile, err := isolateProfile(warn)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, profile.remove()) }()
	profileReady(profile.dir)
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
		Hidden:                     true,
		BackgroundColour:           application.NewRGB(0x0d, 0x0f, 0x1a),
		DevToolsEnabled:            false,
		OpenInspectorOnStartup:     false,
		DefaultContextMenuDisabled: true,
		EnableFileDrop:             false,
		Permissions:                denyAll(),
	})
	var failure atomic.Pointer[error]
	fail := func(err error) {
		if failure.CompareAndSwap(nil, &err) {
			app.Quit()
		}
	}
	var arm sync.Once
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		arm.Do(func() {
			go func() {
				if err := armGuard(win); err != nil {
					fail(err)
				}
			}()
		})
	})
	var ready sync.Once
	win.OnWindowEvent(events.Common.WindowRuntimeReady, func(*application.WindowEvent) {
		runtimeReadySeen()
		if guardReady.Load() {
			ready.Do(func() { afterReady(app, win) })
		}
	})
	watchdog := time.AfterFunc(startTimeout, func() {
		if !guardReady.Load() {
			fail(errors.New("tempo esgotado esperando a janela nativa"))
		}
	})
	defer watchdog.Stop()
	if err := app.Run(); err != nil {
		return err
	}
	if err := failure.Load(); err != nil {
		return errors.Join(errors.New("guarda de navegacao nao instalada"), *err)
	}
	return nil
}
