//go:build !unix

package localagent

import "os"

func openFileForRead(root *os.Root, name string) (*os.File, error) {
	return root.Open(name)
}
