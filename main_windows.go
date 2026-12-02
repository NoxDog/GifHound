//go:build windows

// GifHound — tagged GIF library for Windows
// Copyright (C) 2026 NightHound Dev (NoxDog)
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"os"
	"path/filepath"

	webview2 "github.com/jchv/go-webview2"
)

// appRoot is the folder GifHound.exe sits in: the library, database, settings
// and browser cache all live beside it, so nothing is written to C:.
func appRoot() string {
	if d := os.Getenv("GH_DIR"); d != "" {
		return d
	}
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	return filepath.Dir(exe)
}

func main() {
	updated := len(os.Args) > 1 && os.Args[1] == "--updated"
	if updated {
		if !waitForLock() && alreadyRunning() {
			return
		}
	} else if alreadyRunning() {
		return
	}
	root := appRoot()
	plat := &winPlatform{}
	a, err := NewApp(root, plat)
	if err != nil {
		fatal("GifHound couldn't open its library in\n" + root + "\n\n" + err.Error())
	}
	a.ContainTemp()
	a.JustUpdated = updated
	go a.CleanupUpdate()
	go a.AutoCheckLinks()
	srv, err := NewServer(a, "127.0.0.1:0")
	if err != nil {
		fatal("GifHound couldn't start: " + err.Error())
	}
	go srv.Serve()

	w := webview2.NewWithOptions(webview2.WebViewOptions{
		AutoFocus: true,
		DataPath:  filepath.Join(a.DataDir, "webview"),
		WindowOptions: webview2.WindowOptions{
			Title: appName, Width: 1180, Height: 820, IconId: 1, Center: true,
		},
	})
	if w == nil {
		fatal("GifHound needs the Microsoft Edge WebView2 Runtime.\n\nIt ships with Windows 10/11; if it's missing, install it from:\nhttps://developer.microsoft.com/microsoft-edge/webview2/")
	}
	defer w.Destroy()
	plat.hwnd = uintptr(w.Window())
	plat.ui = func(f func()) { w.Dispatch(f) }
	plat.quit = func() { w.Dispatch(func() { w.Terminate() }) }
	styleTitleBar(plat.hwnd)
	w.SetSize(640, 520, webview2.HintMin)
	w.SetSize(1180, 820, webview2.HintNone)

	if err := startHotkey(a.Settings().Hotkey, func(prev uintptr) {
		plat.ShowPicker(prev)
		a.Emit("picker", nil)
	}); err != nil {
		a.HotkeyErr = err.Error()
	}
	w.Navigate(srv.URL())
	w.Run()
	a.Store.Close()
}
