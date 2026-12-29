//go:build !linux

package service

import (
	"os/exec"
	"sync/atomic"
	"time"
)

// runLowPriority only lowers the priority on Linux, which the image is. Other systems are for development.
func runLowPriority(cmd *exec.Cmd, _ *atomic.Int64) error { return cmd.Run() }

// transferred always differs, so no backup counts as stalled.
func transferred(int64) (string, error) { return time.Now().String(), nil }
