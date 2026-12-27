package agent

import (
	"errors"
	"os"
)

func inheritedFile(int) (*os.File, error) {
	return nil, errors.New("inherited descriptors are not supported on Windows, use --token-file")
}
