//go:build linux

package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// stageReviewArtifactProvider copies one exact ELF into a private executable
// mount, so the provider's installation directory is never exposed.
func stageReviewArtifactProvider(source, digest string) (string, func(), error) {
	root, err := openReviewArtifactExecutable(source)
	if err != nil {
		return "", nil, err
	}
	defer root.Close()
	info, err := root.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 || info.Size() < 4 || info.Size() > 512<<20 {
		return "", nil, errors.New("the review provider must be an executable ELF no larger than 512 MiB")
	}
	var magic [4]byte
	if _, err := root.ReadAt(magic[:], 0); err != nil || magic != [4]byte{0x7f, 'E', 'L', 'F'} {
		return "", nil, errors.New("the review provider is not an ELF executable")
	}
	for _, base := range []string{"/tmp", "/var/tmp"} {
		resolved, err := filepath.EvalSymlinks(base)
		var fs unix.Statfs_t
		if err != nil || resolved != base || unix.Statfs(base, &fs) != nil || fs.Flags&unix.ST_NOEXEC != 0 {
			continue
		}
		dir, err := os.MkdirTemp(base, "quill-artifact-review-")
		if err != nil {
			continue
		}
		cleanup := func() { _ = os.RemoveAll(dir) }
		target := filepath.Join(dir, "codex")
		dst, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
		if err != nil {
			cleanup()
			continue
		}
		hash := sha256.New()
		n, copyErr := io.Copy(io.MultiWriter(dst, hash), io.LimitReader(root, info.Size()+1))
		closeErr := dst.Close()
		if copyErr != nil || closeErr != nil || n != info.Size() || fmt.Sprintf("%x", hash.Sum(nil)) != digest {
			cleanup()
			return "", nil, errors.New("the Codex runtime changed while it was staged")
		}
		return target, cleanup, nil
	}
	return "", nil, errors.New("isolated artifact review needs a private staging directory on an executable temporary filesystem")
}
