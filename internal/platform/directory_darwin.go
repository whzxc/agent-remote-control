package platform

import (
	"errors"

	"golang.org/x/sys/unix"
)

func ExchangeDirectories(first, second string) (bool, error) {
	err := unix.RenamexNp(first, second, unix.RENAME_SWAP)
	if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EINVAL) {
		return false, nil
	}
	return err == nil, err
}
