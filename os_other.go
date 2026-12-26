// Copyright (C) 2026 @coder480 (https://t.me/coder480)
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
)

func opener(p string) {
	c := "xdg-open"
	if runtime.GOOS == "darwin" {
		c = "open"
	}
	exec.Command(c, p).Start()
}
func openWindow(u string) { fmt.Println(u); opener(u) }
func openFolder(p string) { opener(p) }
func showError(s string)  { fmt.Fprintln(os.Stderr, s) }

const nativeSound = false

func playSound(string) {}
func raiseWindow()     {}
