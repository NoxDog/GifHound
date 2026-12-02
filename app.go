// GifHound — tagged GIF library for Windows
// Copyright (C) 2026 NightHound Dev (NoxDog)
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
)

const (
	appName    = "GifHound"
	appVersion = "0.4.0"
)

// Platform is everything that talks to Windows itself.
type Platform interface {
	CopyFiles(paths []string) error  // put files on the clipboard, like Explorer's Copy
	PasteToPrevious() error          // hide GifHound, refocus the app you came from, press Ctrl+V
	BackToPrevious()                 // hide GifHound and refocus the app you came from
	StartDrag(path string) error     // drag a file out of the window
	Reveal(path string)              // show a file or folder in Explorer
	OpenURL(u string)                // open a web page in the default browser
	ApplyUpdate(newExe string) error // swap in a downloaded GifHound.exe and restart
}

// Settings are saved in data/settings.json next to the app.
type Settings struct {
	Hotkey    string  `json:"hotkey"`    // quick picker, e.g. "Ctrl+Alt+G"
	AutoPaste bool    `json:"autoPaste"` // Enter in the picker pastes straight into the previous app
	SendAsGif bool    `json:"sendAsGif"` // convert MP4/WebP to a real GIF when sending
	MaxSendMB float64 `json:"maxSendMB"` // Discord upload limit (10 free, 50/500 Nitro)
	Sort      string  `json:"sort"`
	TileSize  int     `json:"tileSize"`
	// Effects switches the fun effects off one by one ("all" is the master
	// switch). A missing entry means on.
	Effects map[string]bool `json:"effects,omitempty"`
	// NoLinkCheck turns the dead-link checker off: it never runs and its
	// card, chip and RESCUED ribbons are hidden.
	NoLinkCheck bool `json:"noLinkCheck,omitempty"`
}

func defaultSettings() Settings {
	return Settings{Hotkey: "Ctrl+Alt+G", AutoPaste: true, SendAsGif: true, MaxSendMB: 10, Sort: "recent", TileSize: 180}
}

// App ties the library, downloader and UI together. Everything lives under Root.
type App struct {
	Root, DataDir, TmpDir string
	Store                 *Store
	Fetch                 *Fetcher
	Plat                  Platform
	HotkeyErr             string
	JustUpdated           bool // started by the updater; the UI says so once
	links                 LinkCheck
	TG                    *TGImport
	updating              atomic.Bool

	mu       sync.Mutex
	settings Settings
	subs     map[chan []byte]bool
}

// NewApp opens (or creates) the library in root:
//
//	root\library\    the GIFs
//	root\data\       gifhound.db, settings.json, webview cache, temp files
//	root\tools\      ffmpeg.exe
func NewApp(root string, plat Platform) (*App, error) {
	a := &App{Root: root, DataDir: filepath.Join(root, "data"), Plat: plat, subs: map[chan []byte]bool{}}
	a.TmpDir = filepath.Join(a.DataDir, "tmp")
	for _, d := range []string{a.DataDir, a.TmpDir, filepath.Join(root, "library"), filepath.Join(root, "tools")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	clearDir(a.TmpDir)
	clearDir(filepath.Join(a.DataDir, "send"))
	st, err := OpenStore(filepath.Join(a.DataDir, "gifhound.db"), filepath.Join(root, "library"), filepath.Join(a.DataDir, "deleted"))
	if err != nil {
		return nil, err
	}
	a.Store = st
	a.settings = defaultSettings()
	if b, err := os.ReadFile(filepath.Join(a.DataDir, "settings.json")); err == nil {
		json.Unmarshal(b, &a.settings)
	}
	if a.settings.MaxSendMB <= 0 {
		a.settings.MaxSendMB = 10
	}
	a.Fetch = NewFetcher(a, 3)
	a.TG = &TGImport{app: a}
	return a, nil
}

// ContainTemp points every temp file the process makes at data\tmp (never C:).
func (a *App) ContainTemp() {
	os.Setenv("TMP", a.TmpDir)
	os.Setenv("TEMP", a.TmpDir)
	os.Setenv("TMPDIR", a.TmpDir)
}

func clearDir(d string) {
	ents, _ := os.ReadDir(d)
	for _, e := range ents {
		os.RemoveAll(filepath.Join(d, e.Name()))
	}
}

func (a *App) Settings() Settings {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.settings
}

func (a *App) SaveSettings(s Settings) error {
	if s.MaxSendMB <= 0 {
		s.MaxSendMB = 10
	}
	if s.TileSize < 90 || s.TileSize > 400 {
		s.TileSize = 180
	}
	a.mu.Lock()
	a.settings = s
	a.mu.Unlock()
	b, _ := json.MarshalIndent(s, "", "  ")
	return os.WriteFile(filepath.Join(a.DataDir, "settings.json"), b, 0o644)
}

// Emit sends an event to the open UI.
func (a *App) Emit(kind string, data any) {
	b, _ := json.Marshal(map[string]any{"type": kind, "data": data})
	a.mu.Lock()
	defer a.mu.Unlock()
	for c := range a.subs {
		select {
		case c <- b:
		default:
		}
	}
}

func (a *App) subscribe() chan []byte {
	c := make(chan []byte, 512)
	a.mu.Lock()
	a.subs[c] = true
	a.mu.Unlock()
	return c
}

func (a *App) unsubscribe(c chan []byte) {
	a.mu.Lock()
	delete(a.subs, c)
	a.mu.Unlock()
}
