//go:build !windows

package agentflow

import "os/exec"

func hideWindow(*exec.Cmd) {}
