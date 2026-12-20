//go:build unix

package opencodev2

import (
	"os"
	"strconv"
	"syscall"
)

func registrationOwner(file *os.File) (string, error) {
	info, err := file.Stat()
	if err != nil || info.Mode().Perm()&0077 != 0 {
		return "", errRegistration
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Geteuid() {
		return "", errRegistration
	}
	return strconv.Itoa(int(stat.Uid)), nil
}
