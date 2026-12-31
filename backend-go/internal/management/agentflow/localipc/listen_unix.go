//go:build linux || darwin

package localipc

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type socketListener struct {
	listener *net.UnixListener
	dir      *os.File
}

func listen() (listener, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return listenSocket(filepath.Join(home, ".api-proxy", "agent-flow", "ipc"))
}

func privateDir(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	stat, err := os.Lstat(dir)
	if err != nil || !stat.IsDir() || stat.Mode().Perm()&0077 != 0 {
		return errors.New("本机通信目录须仅允许当前用户访问")
	}
	owner, ok := stat.Sys().(*syscall.Stat_t)
	if !ok || int(owner.Uid) != os.Geteuid() {
		return errPeer
	}
	return nil
}

func listenSocket(dir string) (_ listener, err error) {
	if err := privateDir(dir); err != nil {
		return nil, err
	}
	stat, err := os.Lstat(dir)
	if err != nil || !stat.IsDir() {
		return nil, errPeer
	}
	lock, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, lock.Close())
		}
	}()
	opened, err := lock.Stat()
	if err != nil || !os.SameFile(opened, stat) {
		return nil, errPeer
	}
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "gateway.sock")
	if old, err := os.Lstat(path); err == nil {
		if old.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("本机通信地址被其他文件占用")
		}
		conn, dialErr := net.DialTimeout("unix", path, time.Second)
		if dialErr == nil {
			return nil, errors.Join(errors.New("已有网关正在接收编排请求"), conn.Close())
		}
		if !errors.Is(dialErr, syscall.ECONNREFUSED) {
			return nil, dialErr
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: path})
	if err != nil {
		return nil, err
	}
	return &socketListener{listener: ln, dir: lock}, nil
}

func (l *socketListener) close() error {
	err := l.listener.Close()
	if errors.Is(err, net.ErrClosed) {
		// 取消回调可能已关闭套接字，目录锁仍由此处释放。
		err = nil
	}
	return errors.Join(err, l.dir.Close())
}

func (l *socketListener) accept(ctx context.Context) (io.ReadWriteCloser, error) {
	stop := context.AfterFunc(ctx, func() {
		if err := l.listener.SetDeadline(time.Now()); err != nil && !errors.Is(err, net.ErrClosed) {
			// 停机要等 AcceptUnix 返回才能释放目录锁，唤醒失败时只关闭监听套接字。
			log.Printf("[AgentFlow] 唤醒本机监听失败，改为关闭监听套接字：%v", err)
			if closeErr := l.listener.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
				log.Printf("[AgentFlow] 关闭本机监听失败：%v", closeErr)
			}
		}
	})
	defer stop()
	conn, err := l.listener.AcceptUnix()
	if err != nil {
		return nil, err
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	var same bool
	if err := raw.Control(func(fd uintptr) { same = sameUser(int(fd)) }); err != nil || !same {
		return nil, errors.Join(errPeer, err, conn.Close())
	}
	return conn, nil
}
