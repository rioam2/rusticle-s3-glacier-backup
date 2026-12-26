//go:build !linux

package service

import "os/exec"

// runLowPriority only lowers the priority on Linux, which the image is. Other systems are for development.
func runLowPriority(cmd *exec.Cmd) error { return cmd.Run() }
