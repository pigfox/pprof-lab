package capture

import (
	"errors"
	"os"
	"path/filepath"
)

// ArtifactsDirName is the committed artifacts directory, relative to the module
// root.
const ArtifactsDirName = "artifacts"

// ErrModuleRootNotFound is returned when the module root cannot be located.
var ErrModuleRootNotFound = errors.New("capture: no go.mod found above the working directory")

// ModuleRoot walks up from start until it finds the directory holding go.mod.
//
// Tests run with the PACKAGE directory as their working directory, so a guard
// over the repository's committed artifacts cannot use a bare relative path —
// it would resolve against internal/capture and silently find nothing, which is
// the vacuous pass these guards exist to avoid. Locating the module root makes
// the path independent of which package is running.
// filepathAbs is a seam over filepath.Abs, whose error path needs a working
// directory that cannot be resolved. See the seam note in capture.go.
var filepathAbs = filepath.Abs

func ModuleRoot(start string) (string, error) {
	dir, err := filepathAbs(start)
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", ErrModuleRootNotFound
		}
		dir = parent
	}
}

// ArtifactsDir is the absolute path of the committed artifacts directory.
func ArtifactsDir() (string, error) { return ArtifactsDirFrom(".") }

// ArtifactsDirFrom resolves the artifacts directory relative to the module root
// found above start. It is separate from ArtifactsDir so both of its branches
// are reachable from a test without changing the process working directory.
func ArtifactsDirFrom(start string) (string, error) {
	root, err := ModuleRoot(start)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, ArtifactsDirName), nil
}
