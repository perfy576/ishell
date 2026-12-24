package main

import (
	"os"

	"golang.org/x/sys/windows"
)

// Win32 input mode is separate from the console flags restored by Bubble Tea.
// OpenSSH reads VT input and would forward the raw key-down/up records.
func resetSSHInput() {
	out := windows.Handle(os.Stdout.Fd())
	var mode uint32
	if windows.GetConsoleMode(out, &mode) != nil {
		return
	}
	vt := mode | windows.ENABLE_PROCESSED_OUTPUT | windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING
	if vt != mode {
		if windows.SetConsoleMode(out, vt) != nil {
			return
		}
		defer windows.SetConsoleMode(out, mode)
	}
	_, _ = os.Stdout.WriteString("\x1b[?9001l")
}
