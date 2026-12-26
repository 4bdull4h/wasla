// Copyright (C) 2026 @coder480 (https://t.me/coder480)
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

func openWindow(u string) {
	for _, base := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles")} {
		p := filepath.Join(base, "Microsoft", "Edge", "Application", "msedge.exe")
		if _, err := os.Stat(p); base != "" && err == nil {
			if exec.Command(p, "--app="+u, "--window-size=980,760").Start() == nil {
				return
			}
		}
	}
	exec.Command("rundll32", "url.dll,FileProtocolHandler", u).Start()
}

func openFolder(p string) { exec.Command("explorer.exe", p).Start() }

func showError(s string) {
	t, _ := syscall.UTF16PtrFromString(s)
	c, _ := syscall.UTF16PtrFromString("وصلة")
	const flags = 0x10 | 0x80000 | 0x100000 // خطأ + محاذاة يمين + قراءة من اليمين
	syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), flags)
}

const nativeSound = true

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	winmm    = syscall.NewLazyDLL("winmm.dll")
	raiseMu  sync.Mutex
	found    uintptr
	enumProc = syscall.NewCallback(func(h, _ uintptr) uintptr {
		var cls, title [256]uint16
		user32.NewProc("GetClassNameW").Call(h, uintptr(unsafe.Pointer(&cls[0])), 256)
		if !strings.HasPrefix(syscall.UTF16ToString(cls[:]), "Chrome_WidgetWin") {
			return 1
		}
		vis, _, _ := user32.NewProc("IsWindowVisible").Call(h)
		user32.NewProc("GetWindowTextW").Call(h, uintptr(unsafe.Pointer(&title[0])), 256)
		if vis != 0 && strings.Contains(syscall.UTF16ToString(title[:]), "وصلة") {
			found = h
			return 0
		}
		return 1
	})
)

// playSound يشغّل النغمة من البرنامج نفسه، فتُسمع حتى لو كانت النافذة مغلقة.
func playSound(p string) {
	if s, err := syscall.UTF16PtrFromString(p); err == nil {
		const async, noDefault, filename = 0x1, 0x2, 0x20000
		winmm.NewProc("PlaySoundW").Call(uintptr(unsafe.Pointer(s)), 0, async|noDefault|filename)
	}
}

// raiseWindow يظهر النافذة المصغّرة ويومض زرها في شريط المهام.
func raiseWindow() {
	raiseMu.Lock()
	defer raiseMu.Unlock()
	found = 0
	user32.NewProc("EnumWindows").Call(enumProc, 0)
	if found == 0 {
		return
	}
	if min, _, _ := user32.NewProc("IsIconic").Call(found); min != 0 {
		user32.NewProc("ShowWindowAsync").Call(found, 9)
	}
	user32.NewProc("SetForegroundWindow").Call(found)
	fi := struct {
		size           uint32
		hwnd           uintptr
		flags, n, rate uint32
	}{hwnd: found, flags: 0x3 | 0xC, n: 5}
	fi.size = uint32(unsafe.Sizeof(fi))
	user32.NewProc("FlashWindowEx").Call(uintptr(unsafe.Pointer(&fi)))
}
