//go:build !windows

package realpath

import "path/filepath"

func of(path string) (string, error) { return filepath.EvalSymlinks(path) }
