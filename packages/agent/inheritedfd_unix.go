//go:build !windows

package agent

import (
	"os"
	"syscall"
)

// inheritedFile wraps a descriptor passed by the parent process and keeps it
// from leaking into extensions and tools.
func inheritedFile(fd int) (*os.File, error) {
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return nil, err
	}
	syscall.CloseOnExec(fd)
	return os.NewFile(uintptr(fd), "token-fd"), nil
}
