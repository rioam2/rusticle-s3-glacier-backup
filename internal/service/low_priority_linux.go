package service

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
)

// runLowPriority runs a program that lets others go first at the CPU and the disk. pid is its number while it runs.
func runLowPriority(cmd *exec.Cmd, pid *atomic.Int64) error {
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
		if err := cmd.Start(); err != nil {
			done <- err
			return
		}
		pid.Store(int64(cmd.Process.Pid))
		err = cmd.Wait()
		pid.Store(0) // before the next program can start and store its own
		done <- err
	}()
	return <-done
}

// transferred says how much a program has read and written, also over the network. It is empty without one.
func transferred(pid int64) (string, error) {
	if pid == 0 {
		return "", nil
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/io", pid))
	read, _, _ := strings.Cut(string(data), "syscr:") // after rchar and wchar
	return read, err
}
