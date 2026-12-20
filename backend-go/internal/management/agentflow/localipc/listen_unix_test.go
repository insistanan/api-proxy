//go:build linux || darwin

package localipc

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func isolatedEndpoint(t *testing.T) (func() (listener, error), func() (io.ReadWriteCloser, error)) {
	t.Helper()
	base, err := os.MkdirTemp("", "af-ipc-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.RemoveAll(base)
	})
	dir := filepath.Join(base, "ipc")
	open := func() (listener, error) {
		return listenSocket(dir)
	}
	dial := func() (io.ReadWriteCloser, error) {
		return net.DialTimeout("unix", filepath.Join(dir, "gateway.sock"), 2*time.Second)
	}
	return open, dial
}
