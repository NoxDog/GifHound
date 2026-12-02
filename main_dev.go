//go:build !windows

// GifHound — tagged GIF library for Windows
// Copyright (C) 2026 NightHound Dev (NoxDog)
// SPDX-License-Identifier: GPL-3.0-or-later

package main

// Development harness: the same app and UI in a normal browser, with the
// Windows-only actions just logged.

import (
	"errors"
	"log"
	"os"
	"os/exec"
)

type devPlatform struct{}

func (devPlatform) CopyFiles(p []string) error { log.Println("copy to clipboard:", p); return nil }
func (devPlatform) PasteToPrevious() error     { log.Println("paste into previous app"); return nil }
func (devPlatform) BackToPrevious()            { log.Println("back to previous app") }
func (devPlatform) StartDrag(p string) error   { log.Println("drag out:", p); return nil }
func (devPlatform) Reveal(p string)            { log.Println("reveal:", p) }
func (devPlatform) OpenURL(u string)           { log.Println("open:", u) }
func hideConsole(*exec.Cmd)                    {}
func (devPlatform) ApplyUpdate(p string) error {
	log.Println("would swap in update:", p)
	return errors.New("updating only works in the Windows app")
}

func main() {
	root := os.Getenv("GH_DIR")
	if root == "" {
		root = os.TempDir() + "/GifHound"
	}
	a, err := NewApp(root, devPlatform{})
	if err != nil {
		log.Fatal(err)
	}
	a.ContainTemp()
	go a.AutoCheckLinks()
	addr := os.Getenv("GH_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8767"
	}
	s, err := NewServer(a, addr)
	if err != nil {
		log.Fatal(err)
	}
	log.Println("open", s.URL())
	if os.Getenv("GH_PICKER") != "" {
		go func() { a.Emit("picker", nil) }()
	}
	log.Fatal(s.Serve())
}
