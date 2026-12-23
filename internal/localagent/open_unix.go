//go:build unix

package localagent

import (
	"os"
	"syscall"
)

func openFileForRead(root *os.Root, name string) (*os.File, error) {
	// Avoid blocking if another process replaces the regular file with a FIFO.
	return root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
