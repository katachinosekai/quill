//go:build !linux

package main

import (
	"errors"
	"os"
)

func openReviewArtifactFile(*os.File, string) (*os.File, error) {
	return nil, errors.New("isolated artifact review requires Linux")
}

func openReviewArtifactExecutable(string) (*os.File, error) {
	return nil, errors.New("isolated artifact review requires Linux")
}

func stageReviewArtifactProvider(string, string) (string, func(), error) {
	return "", nil, errors.New("isolated artifact review requires Linux")
}
