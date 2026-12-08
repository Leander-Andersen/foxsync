//go:build !windows

package platform

import "errors"

// FileHolders lists the processes that have the file open. Only implemented on Windows (the Linux agent
// reads the browser's lock symlink instead); here it reports nothing.
func FileHolders(string) ([]int, error) { return nil, nil }

// ImageName is the path of the program a process runs. Only implemented on Windows.
func ImageName(int) (string, error) { return "", errors.New("not supported on this system") }
