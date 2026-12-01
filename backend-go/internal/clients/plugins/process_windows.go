package plugins

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 创建时加入 Job，取消或退出时同时回收 CLI、包管理器及其子进程。
func runProcess(ctx context.Context, command *exec.Cmd) (result error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, windows.CloseHandle(job)) }()
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return err
	}
	attributes, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return err
	}
	defer attributes.Delete()
	const jobList = 0x0002000d
	if err := attributes.Update(jobList, unsafe.Pointer(&job), unsafe.Sizeof(job)); err != nil {
		return err
	}
	stdout, outWriter, err := os.Pipe()
	if err != nil {
		return err
	}
	defer stdout.Close()
	defer outWriter.Close()
	stderr, errWriter, err := os.Pipe()
	if err != nil {
		return err
	}
	defer stderr.Close()
	defer errWriter.Close()
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer null.Close()
	handles := []windows.Handle{windows.Handle(null.Fd()), windows.Handle(outWriter.Fd()), windows.Handle(errWriter.Fd())}
	for _, handle := range handles {
		if err := windows.SetHandleInformation(handle, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
			return err
		}
	}
	if err := attributes.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&handles[0]), uintptr(len(handles))*unsafe.Sizeof(handles[0])); err != nil {
		return err
	}
	application, err := windows.UTF16PtrFromString(command.Path)
	if err != nil {
		return err
	}
	arguments := make([]string, len(command.Args))
	for index, argument := range command.Args {
		arguments[index] = windows.EscapeArg(argument)
	}
	line := strings.Join(arguments, " ")
	if strings.EqualFold(filepath.Base(command.Path), "cmd.exe") {
		// cmd /s /c 要求整条命令再加外层引号；每个数据参数已由 run 校验。
		quoted := make([]string, len(command.Args)-4)
		for index, argument := range command.Args[4:] {
			quoted[index] = "\"" + argument + "\""
		}
		line = windows.EscapeArg(command.Args[0]) + " /d /s /c \"" + strings.Join(quoted, " ") + "\""
	}
	commandLine, err := windows.UTF16PtrFromString(line)
	if err != nil {
		return err
	}
	directory, err := windows.UTF16PtrFromString(command.Dir)
	if err != nil {
		return err
	}
	values := map[string]string{}
	for _, entry := range command.Env {
		name, _, ok := strings.Cut(entry, "=")
		if ok {
			values[strings.ToUpper(name)] = entry
		}
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	environment := []uint16{}
	for _, key := range keys {
		value, err := windows.UTF16FromString(values[key])
		if err != nil {
			return err
		}
		environment = append(environment, value...)
	}
	environment = append(environment, 0)
	startup := windows.StartupInfoEx{ProcThreadAttributeList: attributes.List()}
	startup.Cb = uint32(unsafe.Sizeof(startup))
	startup.Flags = windows.STARTF_USESTDHANDLES
	startup.StdInput, startup.StdOutput, startup.StdErr = handles[0], handles[1], handles[2]
	var process windows.ProcessInformation
	if err := windows.CreateProcess(application, commandLine, nil, nil, true, windows.CREATE_NO_WINDOW|windows.EXTENDED_STARTUPINFO_PRESENT|windows.CREATE_UNICODE_ENVIRONMENT, &environment[0], directory, &startup.StartupInfo, &process); err != nil {
		return err
	}
	defer func() { result = errors.Join(result, windows.CloseHandle(process.Process)) }()
	threadErr := windows.CloseHandle(process.Thread)
	writerErr := errors.Join(outWriter.Close(), errWriter.Close())
	output := make(chan error, 2)
	go func() { _, err := io.Copy(command.Stdout, stdout); output <- err }()
	go func() { _, err := io.Copy(command.Stderr, stderr); output <- err }()
	waited := make(chan error, 1)
	go func() { _, err := windows.WaitForSingleObject(process.Process, windows.INFINITE); waited <- err }()
	var waitErr error
	select {
	case waitErr = <-waited:
	case <-ctx.Done():
		waitErr = errors.Join(ctx.Err(), windows.TerminateJobObject(job, 1), <-waited)
	}
	var code uint32
	codeErr := windows.GetExitCodeProcess(process.Process, &code)
	// 父进程退出后仍可能有持有输出管道的后代，主动终止整个 Job。
	killErr := windows.TerminateJobObject(job, 1)
	if code != 0 {
		waitErr = errors.Join(waitErr, fmt.Errorf("退出码 %d", code))
	}
	return errors.Join(waitErr, codeErr, threadErr, writerErr, killErr, <-output, <-output)
}
