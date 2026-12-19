//go:build !linux

package host

import (
	"fmt"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

// configureChild is a no-op off Linux: there is no portable equivalent of
// Pdeathsig, so after a SIGKILL of hakari (macOS) or a hard kill (Windows) a
// llama-server child can survive and must be stopped by hand. Graceful
// shutdown (SIGINT/SIGTERM) still stops children everywhere.
func configureChild(cmd *exec.Cmd) {}

func startCmd(cmd *exec.Cmd) error { return cmd.Start() }

func detectSystemMemory() (int64, error) {
	if runtime.GOOS == "darwin" {
		cmd := exec.Command("sysctl", "-n", "hw.memsize")
		out, err := cmd.Output()
		if err == nil {
			mem, parseErr := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
			if parseErr == nil && mem > 0 {
				return mem, nil
			}
		}
	}
	return 0, fmt.Errorf("unable to detect system memory")
}

func getProcessRAM(pid int) int64 {
	return 0
}

func isOOMSignal(waitErr error) bool {
	return false
}
