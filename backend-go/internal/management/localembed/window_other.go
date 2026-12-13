//go:build !windows

package localembed

import "os/exec"

func hideWindow(*exec.Cmd) {}
