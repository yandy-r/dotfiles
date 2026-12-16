//go:build !unix

package backend

import "errors"

// statAptFile is unsupported without Unix file ownership; apt hosts are Linux.
func statAptFile(string) (aptFileMeta, error) {
	return aptFileMeta{}, errors.ErrUnsupported
}
