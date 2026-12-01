//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

// hideWindow stops ping and arp from flashing a console window.
func hideWindow(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

// detach starts the new version in its own console window, so it outlives this one.
func detach(c *exec.Cmd) {
	c.Stdout, c.Stderr = nil, nil
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000010 | 0x00000200} // CREATE_NEW_CONSOLE | CREATE_NEW_PROCESS_GROUP
}
