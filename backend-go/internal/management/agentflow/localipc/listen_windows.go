package localipc

import (
	"context"
	"errors"
	"io"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

type pipeListener struct {
	name *uint16
	sid  *windows.SID
	sd   *windows.SECURITY_DESCRIPTOR
	next windows.Handle
}

func listen() (listener, error) {
	return listenPipe(`\\.\pipe\api-proxy-agent-flow-`)
}

func listenPipe(prefix string) (listener, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	sid := user.User.Sid.String()
	if sid == "" {
		return nil, errPeer
	}
	name, err := windows.UTF16PtrFromString(prefix + sid)
	if err != nil {
		return nil, err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;" + sid + ")")
	if err != nil {
		return nil, err
	}
	l := &pipeListener{name: name, sid: user.User.Sid, sd: sd}
	l.next, err = l.create(windows.FILE_FLAG_FIRST_PIPE_INSTANCE)
	if err != nil {
		return nil, err
	}
	return l, nil
}

func (l *pipeListener) create(flags uint32) (windows.Handle, error) {
	var attrs windows.SecurityAttributes
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	attrs.SecurityDescriptor = l.sd
	return windows.CreateNamedPipe(l.name, flags|windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED,
		windows.PIPE_REJECT_REMOTE_CLIENTS|windows.PIPE_TYPE_BYTE, windows.PIPE_UNLIMITED_INSTANCES, 65536, 65536, 3000, &attrs)
}

func (l *pipeListener) close() error {
	return windows.CloseHandle(l.next)
}

func (l *pipeListener) accept(ctx context.Context) (io.ReadWriteCloser, error) {
	for ctx.Err() == nil {
		pipe := l.next
		connectErr := connectPipe(ctx, pipe)
		if connectErr != nil && !errors.Is(connectErr, windows.ERROR_NO_DATA) &&
			!errors.Is(connectErr, windows.ERROR_BROKEN_PIPE) && !errors.Is(connectErr, windows.ERROR_PIPE_NOT_CONNECTED) {
			return nil, connectErr
		}
		// 即使对端在 ConnectNamedPipe 前已退出，也先保留下一实例再关闭旧句柄。
		next, err := l.create(0)
		if err != nil {
			return nil, err
		}
		l.next = next
		if connectErr == nil && l.sameUser(pipe) {
			return os.NewFile(uintptr(pipe), "agent-flow"), nil
		}
		if err := windows.CloseHandle(pipe); err != nil {
			return nil, err
		}
		if connectErr == nil {
			return nil, errPeer
		}
	}
	return nil, ctx.Err()
}

func connectPipe(ctx context.Context, pipe windows.Handle) (err error) {
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := windows.CloseHandle(event); closeErr != nil && err == nil {
			err = closeErr
		}
	}()
	op := &windows.Overlapped{HEvent: event}
	err = windows.ConnectNamedPipe(pipe, op)
	if errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
		return nil
	}
	if !errors.Is(err, windows.ERROR_IO_PENDING) {
		return err
	}
	cancelled := make(chan struct{})
	var cancelErr error
	stop := context.AfterFunc(ctx, func() {
		defer close(cancelled)
		if cerr := windows.CancelIoEx(pipe, op); cerr != nil && !errors.Is(cerr, windows.ERROR_NOT_FOUND) {
			cancelErr = cerr
		}
	})
	var count uint32
	err = windows.GetOverlappedResult(pipe, op, &count, true)
	if !stop() {
		<-cancelled
		if cancelErr != nil && err == nil {
			err = cancelErr
		}
	}
	return err
}

func (l *pipeListener) sameUser(pipe windows.Handle) bool {
	var pid uint32
	if err := windows.GetNamedPipeClientProcessId(pipe, &pid); err != nil || pid == 0 {
		return false
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	var token windows.Token
	tokenErr := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token)
	closeErr := windows.CloseHandle(process)
	if tokenErr != nil || closeErr != nil {
		if tokenErr == nil && token.Close() != nil {
			return false
		}
		return false
	}
	user, err := token.GetTokenUser()
	if token.Close() != nil {
		return false
	}
	runtime.KeepAlive(l.sd)
	return err == nil && user.User.Sid.Equals(l.sid)
}
