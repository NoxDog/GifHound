//go:build windows

// GifHound — tagged GIF library for Windows
// Copyright (C) 2026 NightHound Dev (NoxDog)
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	user32                  = syscall.NewLazyDLL("user32.dll")
	procRegisterHotKey      = user32.NewProc("RegisterHotKey")
	procGetMessageW         = user32.NewProc("GetMessageW")
	procMessageBoxW         = user32.NewProc("MessageBoxW")
	procGetForegroundWindow = user32.NewProc("GetForegroundWindow")
	procSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	procShowWindow          = user32.NewProc("ShowWindow")
	procIsIconic            = user32.NewProc("IsIconic")
	procBringWindowToTop    = user32.NewProc("BringWindowToTop")
	procGetWindowThreadPID  = user32.NewProc("GetWindowThreadProcessId")
	procAttachThreadInput   = user32.NewProc("AttachThreadInput")
	procSendInput           = user32.NewProc("SendInput")
	procOpenClipboard       = user32.NewProc("OpenClipboard")
	procEmptyClipboard      = user32.NewProc("EmptyClipboard")
	procSetClipboardData    = user32.NewProc("SetClipboardData")
	procCloseClipboard      = user32.NewProc("CloseClipboard")
	procRegisterClipFormat  = user32.NewProc("RegisterClipboardFormatW")
	procFindWindowW         = user32.NewProc("FindWindowW")
	procIsWindow            = user32.NewProc("IsWindow")
	kernel32                = syscall.NewLazyDLL("kernel32.dll")
	procGetCurThreadId      = kernel32.NewProc("GetCurrentThreadId")
	procGlobalAlloc         = kernel32.NewProc("GlobalAlloc")
	procGlobalLock          = kernel32.NewProc("GlobalLock")
	procGlobalUnlock        = kernel32.NewProc("GlobalUnlock")
	procGlobalFree          = kernel32.NewProc("GlobalFree")
	procCreateMutexW        = kernel32.NewProc("CreateMutexW")
	procCloseHandle         = kernel32.NewProc("CloseHandle")
	dwmapi                  = syscall.NewLazyDLL("dwmapi.dll")
	procDwmSetWindowAttr    = dwmapi.NewProc("DwmSetWindowAttribute")
	shell32                 = syscall.NewLazyDLL("shell32.dll")
	procSHCreateItemFromPN  = shell32.NewProc("SHCreateItemFromParsingName")
	procSHDoDragDrop        = shell32.NewProc("SHDoDragDrop")
	ole32                   = syscall.NewLazyDLL("ole32.dll")
	procOleInitialize       = ole32.NewProc("OleInitialize")
)

type winPlatform struct {
	hwnd uintptr
	ui   func(func()) // runs on the window's thread and waits
	quit func()       // closes the window so GifHound exits

	mu   sync.Mutex
	prev uintptr // the window that was in front when the picker hotkey was pressed
}

func (p *winPlatform) onUI(f func()) {
	done := make(chan struct{})
	p.ui(func() { defer close(done); f() })
	<-done
}

// ---- clipboard: files, exactly like Explorer's Copy ----

func (p *winPlatform) CopyFiles(paths []string) error {
	var err error
	p.onUI(func() { err = copyFilesToClipboard(p.hwnd, paths) })
	return err
}

func copyFilesToClipboard(hwnd uintptr, paths []string) error {
	// DROPFILES header (20 bytes) + UTF-16 paths, each NUL-terminated, plus a final NUL
	var chars []uint16
	for _, p := range paths {
		chars = append(chars, utf16.Encode([]rune(p))...)
		chars = append(chars, 0)
	}
	chars = append(chars, 0)
	size := 20 + len(chars)*2
	h, _, _ := procGlobalAlloc.Call(0x0042, uintptr(size)) // GMEM_MOVEABLE|GMEM_ZEROINIT
	if h == 0 {
		return fmt.Errorf("out of memory")
	}
	ptr, _, _ := procGlobalLock.Call(h)
	if ptr == 0 {
		procGlobalFree.Call(h)
		return fmt.Errorf("clipboard memory lock failed")
	}
	buf := unsafe.Slice((*byte)(unsafe.Pointer(ptr)), size)
	*(*uint32)(unsafe.Pointer(&buf[0])) = 20 // pFiles
	*(*uint32)(unsafe.Pointer(&buf[16])) = 1 // fWide
	copy(buf[20:], unsafe.Slice((*byte)(unsafe.Pointer(&chars[0])), len(chars)*2))
	procGlobalUnlock.Call(h)

	// "Preferred DropEffect" = copy, so pasting never moves the file
	name, _ := syscall.UTF16PtrFromString("Preferred DropEffect")
	cf, _, _ := procRegisterClipFormat.Call(uintptr(unsafe.Pointer(name)))
	h2, _, _ := procGlobalAlloc.Call(0x0042, 4)
	if p2, _, _ := procGlobalLock.Call(h2); p2 != 0 {
		*(*uint32)(unsafe.Pointer(p2)) = 1
		procGlobalUnlock.Call(h2)
	}

	var opened uintptr
	for i := 0; i < 10; i++ { // another app may be holding the clipboard for a moment
		if opened, _, _ = procOpenClipboard.Call(hwnd); opened != 0 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if opened == 0 {
		procGlobalFree.Call(h)
		procGlobalFree.Call(h2)
		return fmt.Errorf("the clipboard is busy, try again")
	}
	defer procCloseClipboard.Call()
	procEmptyClipboard.Call()
	if r, _, _ := procSetClipboardData.Call(15, h); r == 0 { // CF_HDROP
		procGlobalFree.Call(h)
		procGlobalFree.Call(h2)
		return fmt.Errorf("couldn't put the file on the clipboard")
	}
	if cf != 0 {
		if r, _, _ := procSetClipboardData.Call(cf, h2); r == 0 {
			procGlobalFree.Call(h2)
		}
	} else {
		procGlobalFree.Call(h2)
	}
	return nil
}

// ---- picker: jump in front, then hand focus back ----

func (p *winPlatform) setPrev(h uintptr) {
	p.mu.Lock()
	if h != p.hwnd {
		p.prev = h
	}
	p.mu.Unlock()
}

func (p *winPlatform) getPrev() uintptr {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.prev != 0 {
		if ok, _, _ := procIsWindow.Call(p.prev); ok == 0 {
			p.prev = 0
		}
	}
	return p.prev
}

func forceForeground(hwnd uintptr) {
	fg, _, _ := procGetForegroundWindow.Call()
	cur, _, _ := procGetCurThreadId.Call()
	fgThread, _, _ := procGetWindowThreadPID.Call(fg, 0)
	if fgThread != 0 && fgThread != cur {
		procAttachThreadInput.Call(fgThread, cur, 1)
		defer procAttachThreadInput.Call(fgThread, cur, 0)
	}
	if ic, _, _ := procIsIconic.Call(hwnd); ic != 0 {
		procShowWindow.Call(hwnd, 9) // SW_RESTORE
	} else {
		procShowWindow.Call(hwnd, 5) // SW_SHOW
	}
	procBringWindowToTop.Call(hwnd)
	procSetForegroundWindow.Call(hwnd)
}

// ShowPicker brings GifHound to the front, remembering where you were.
func (p *winPlatform) ShowPicker(prev uintptr) {
	p.setPrev(prev)
	p.onUI(func() { forceForeground(p.hwnd) })
}

func (p *winPlatform) BackToPrevious() {
	prev := p.getPrev()
	p.onUI(func() {
		procShowWindow.Call(p.hwnd, 6) // SW_MINIMIZE
		if prev != 0 {
			forceForeground(prev)
		}
	})
}

// keyInput is INPUT{type=KEYBOARD, KEYBDINPUT}; 40 bytes on amd64.
type keyInput struct {
	typ   uint32
	_     uint32
	vk    uint16
	scan  uint16
	flags uint32
	time  uint32
	_     uint32
	extra uintptr
	_     [8]byte
}

func (p *winPlatform) PasteToPrevious() error {
	prev := p.getPrev()
	if prev == 0 {
		return fmt.Errorf("copied, but there's no app to paste into. Press Ctrl+V where you want it")
	}
	p.BackToPrevious()
	time.Sleep(180 * time.Millisecond)
	const up = 0x0002
	keys := []keyInput{
		{typ: 1, vk: 0x10, flags: up}, {typ: 1, vk: 0x12, flags: up}, // release Shift/Alt in case they're held
		{typ: 1, vk: 0x11}, {typ: 1, vk: 0x56}, {typ: 1, vk: 0x56, flags: up}, {typ: 1, vk: 0x11, flags: up},
	}
	procSendInput.Call(uintptr(len(keys)), uintptr(unsafe.Pointer(&keys[0])), unsafe.Sizeof(keys[0]))
	return nil
}

// ---- drag a file out of the window ----

type guid struct {
	d1     uint32
	d2, d3 uint16
	d4     [8]byte
}

var (
	iidIShellItem  = guid{0x43826d1e, 0xe718, 0x42ee, [8]byte{0xbc, 0x55, 0xa1, 0xe2, 0x61, 0xc3, 0x7b, 0xfe}}
	iidIDataObject = guid{0x0000010e, 0, 0, [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	bhidDataObject = guid{0xb8c0bd9f, 0xed24, 0x455c, [8]byte{0x83, 0xe6, 0xd5, 0x39, 0x0c, 0x4f, 0xe8, 0xc4}}
)

func comCall(obj uintptr, idx int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(unsafe.Pointer(obj))
	fn := *(*uintptr)(unsafe.Pointer(vtbl + uintptr(idx)*unsafe.Sizeof(uintptr(0))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, args...)...)
	return r
}

func (p *winPlatform) StartDrag(path string) error {
	var err error
	p.onUI(func() {
		procOleInitialize.Call(0)
		wp, _ := syscall.UTF16PtrFromString(path)
		var item uintptr
		if hr, _, _ := procSHCreateItemFromPN.Call(uintptr(unsafe.Pointer(wp)), 0, uintptr(unsafe.Pointer(&iidIShellItem)), uintptr(unsafe.Pointer(&item))); int32(hr) < 0 || item == 0 {
			err = fmt.Errorf("couldn't start the drag (0x%x)", uint32(hr))
			return
		}
		defer comCall(item, 2) // Release
		var data uintptr
		if hr := comCall(item, 3, 0, uintptr(unsafe.Pointer(&bhidDataObject)), uintptr(unsafe.Pointer(&iidIDataObject)), uintptr(unsafe.Pointer(&data))); int32(hr) < 0 || data == 0 {
			err = fmt.Errorf("couldn't start the drag (0x%x)", uint32(hr))
			return
		}
		defer comCall(data, 2)
		var effect uint32
		procSHDoDragDrop.Call(p.hwnd, data, 0, 1 /*DROPEFFECT_COPY*/, uintptr(unsafe.Pointer(&effect)))
	})
	return err
}

func (p *winPlatform) Reveal(path string) {
	st, err := os.Stat(path)
	var cmd *exec.Cmd
	if err == nil && !st.IsDir() {
		cmd = exec.Command("explorer.exe", "/select,", path)
	} else {
		cmd = exec.Command("explorer.exe", path)
	}
	cmd.Start()
}

func (p *winPlatform) OpenURL(u string) {
	exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", u).Start()
}

func hideConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}

// ---- global hotkey ----

func parseHotkey(spec string) (mods, vk uintptr, err error) {
	parts := strings.Split(strings.ToUpper(strings.ReplaceAll(spec, " ", "")), "+")
	for i, part := range parts {
		last := i == len(parts)-1
		switch {
		case part == "CTRL" || part == "CONTROL":
			mods |= 0x2
		case part == "ALT":
			mods |= 0x1
		case part == "SHIFT":
			mods |= 0x4
		case part == "WIN":
			mods |= 0x8
		case last && len(part) == 1 && (part[0] >= 'A' && part[0] <= 'Z' || part[0] >= '0' && part[0] <= '9'):
			vk = uintptr(part[0])
		case last && part == "SPACE":
			vk = 0x20
		case last && len(part) >= 2 && part[0] == 'F':
			var n int
			if _, e := fmt.Sscanf(part[1:], "%d", &n); e == nil && n >= 1 && n <= 24 {
				vk = uintptr(0x70 + n - 1)
			}
		}
	}
	if vk == 0 {
		return 0, 0, fmt.Errorf("can't read the hotkey %q", spec)
	}
	return mods | 0x4000, vk, nil // MOD_NOREPEAT
}

type winMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      struct{ x, y int32 }
	private uint32
}

// startHotkey registers a system-wide hotkey on its own thread.
func startHotkey(spec string, fire func(prev uintptr)) error {
	mods, vk, err := parseHotkey(spec)
	if err != nil {
		return err
	}
	errc := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		if r, _, _ := procRegisterHotKey.Call(0, 1, mods, vk); r == 0 {
			errc <- fmt.Errorf("%s is already used by another program. Pick another in Settings", spec)
			return
		}
		errc <- nil
		var m winMsg
		for {
			r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(r) <= 0 {
				return
			}
			if m.message == 0x0312 { // WM_HOTKEY
				fg, _, _ := procGetForegroundWindow.Call()
				go fire(fg)
			}
		}
	}()
	return <-errc
}

// ---- window chrome and startup helpers ----

func styleTitleBar(hwnd uintptr) {
	if procDwmSetWindowAttr.Find() != nil {
		return
	}
	on := int32(1)
	procDwmSetWindowAttr.Call(hwnd, 20, uintptr(unsafe.Pointer(&on)), 4) // dark mode
	caption := uint32(0x00180B05)                                        // #050b18
	procDwmSetWindowAttr.Call(hwnd, 35, uintptr(unsafe.Pointer(&caption)), 4)
	text := uint32(0x00FFE9C6) // #c6e9ff
	procDwmSetWindowAttr.Call(hwnd, 36, uintptr(unsafe.Pointer(&text)), 4)
}

func fatal(msg string) {
	t, _ := syscall.UTF16PtrFromString(appName)
	m, _ := syscall.UTF16PtrFromString(msg)
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x10)
	os.Exit(1)
}

// alreadyRunning focuses the open GifHound instead of starting a second one.
func alreadyRunning() bool {
	name, _ := syscall.UTF16PtrFromString("Local\\NightHound.GifHound")
	_, _, err := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(name)))
	if err != syscall.Errno(183) { // ERROR_ALREADY_EXISTS
		return false
	}
	title, _ := syscall.UTF16PtrFromString(appName)
	if h, _, _ := procFindWindowW.Call(0, uintptr(unsafe.Pointer(title))); h != 0 {
		forceForeground(h)
	}
	return true
}

// waitForLock is used by a freshly updated GifHound: the old copy is still
// closing, so wait (up to 20s) for it to let go of the single-instance lock.
func waitForLock() bool {
	name, _ := syscall.UTF16PtrFromString("Local\\NightHound.GifHound")
	for i := 0; i < 80; i++ {
		h, _, err := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(name)))
		if err != syscall.Errno(183) {
			return true
		}
		procCloseHandle.Call(h)
		time.Sleep(250 * time.Millisecond)
	}
	return false
}

// ApplyUpdate moves the running exe aside (Windows allows renaming a running
// exe, not deleting it), puts the new one in its place, starts it and closes
// this copy. Everything stays inside the GifHound folder.
func (p *winPlatform) ApplyUpdate(newExe string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	old := filepath.Join(filepath.Dir(newExe), "GifHound.old.exe")
	os.Remove(old)
	if err := os.Rename(exe, old); err != nil {
		return fmt.Errorf("couldn't move the old GifHound.exe aside: %v", err)
	}
	if err := os.Rename(newExe, exe); err != nil {
		os.Rename(old, exe)
		return fmt.Errorf("couldn't put the new GifHound.exe in place: %v", err)
	}
	cmd := exec.Command(exe, "--updated")
	cmd.Dir = filepath.Dir(exe)
	if err := cmd.Start(); err != nil {
		os.Rename(exe, newExe)
		os.Rename(old, exe)
		return fmt.Errorf("couldn't start the new version: %v", err)
	}
	if p.quit != nil {
		go func() { time.Sleep(400 * time.Millisecond); p.quit() }()
	}
	return nil
}
