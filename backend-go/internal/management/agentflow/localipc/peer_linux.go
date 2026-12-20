package localipc

import (
	"os"

	"golang.org/x/sys/unix"
)

func sameUser(fd int) bool {
	cred, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	return err == nil && cred.Pid > 0 && int(cred.Uid) == os.Geteuid()
}
