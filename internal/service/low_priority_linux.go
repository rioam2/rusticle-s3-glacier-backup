package service

import (
	"errors"
	"os/exec"
	"runtime"
	"syscall"
)

// runLowPriority runs a program that lets others go first at the CPU and the disk.
func runLowPriority(cmd *exec.Cmd) error {
	done := make(chan error)
	go func() {
		// On Linux, threads have their own priority and hand it to the programs they start. This one is
		// never unlocked, so it ends with this function and nothing else runs at its priority.
		runtime.LockOSThread()
		const self, bestEffort, lowest = 1, 2 << 13, 7 // from linux/ioprio.h
		err := syscall.Setpriority(syscall.PRIO_PROCESS, 0, 19)
		if _, _, e := syscall.RawSyscall(syscall.SYS_IOPRIO_SET, self, 0, bestEffort|lowest); e != 0 {
			err = errors.Join(err, e)
		}
		if err != nil {
			done <- err
			return
		}
		// If the service is killed, no rustic is left behind that a new service doesn't know about.
		cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
		done <- cmd.Run()
	}()
	return <-done
}
