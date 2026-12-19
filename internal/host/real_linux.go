//go:build linux

package host

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

// configureChild makes the kernel kill the child if hakari dies, however it
// dies (including SIGKILL), so a crash never leaves llama-server holding a
// model and a port.
func configureChild(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL
}

// Pdeathsig is delivered when the *thread* that created the child exits, not
// when the process does. Go may run any goroutine on any thread and retires
// threads freely, so children are started from one dedicated goroutine that is
// locked to its own OS thread for the life of the process.
var spawner struct {
	once sync.Once
	jobs chan func()
}

// startCmd starts cmd from the dedicated, never-exiting spawner thread.
func startCmd(cmd *exec.Cmd) error {
	spawner.once.Do(func() {
		spawner.jobs = make(chan func())
		go func() {
			runtime.LockOSThread() // never unlocked: the thread lives as long as hakari
			for job := range spawner.jobs {
				job()
			}
		}()
	})
	res := make(chan error, 1)
	spawner.jobs <- func() { res <- cmd.Start() }
	return <-res
}

func detectSystemMemory() (int64, error) {
	f, err := os.Open("/proc/meminfo")
	if err == nil {
		defer f.Close()
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "MemTotal:") {
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					kb, parseErr := strconv.ParseInt(fields[1], 10, 64)
					if parseErr == nil && kb > 0 {
						return kb * 1024, nil
					}
				}
			}
		}
	}
	var info syscall.Sysinfo_t
	if err := syscall.Sysinfo(&info); err == nil {
		return int64(info.Totalram) * int64(info.Unit), nil
	}
	return 0, fmt.Errorf("unable to detect system memory")
}

func getProcessRAM(pid int) int64 {
	if pid <= 0 {
		return 0
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/statm", pid))
	if err == nil {
		fields := strings.Fields(string(data))
		if len(fields) >= 2 {
			pages, parseErr := strconv.ParseInt(fields[1], 10, 64)
			if parseErr == nil && pages > 0 {
				return pages * int64(os.Getpagesize())
			}
		}
	}
	return 0
}

func isOOMSignal(waitErr error) bool {
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		if status, ok := exitErr.Sys().(syscall.WaitStatus); ok {
			if status.Signaled() && status.Signal() == syscall.SIGKILL {
				return true
			}
		}
	}
	return false
}
