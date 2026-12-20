// Command agentflow_archive converts an offline v2 snapshot without starting the gateway.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"

	"insistanan/api-proxy/internal/management/agentflow"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "编排归档未完成，", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	flags := flag.NewFlagSet("agentflow_archive", flag.ContinueOnError)
	dir := flags.String("snapshot", "", "独立快照目录的绝对路径，包含 runtime-v2.db 和 attachments")
	stopped := flags.Bool("writers-stopped", false, "确认已停止旧网关和监督进程，并核对所有在途任务")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || !filepath.IsAbs(*dir) {
		return errors.New("请用 -snapshot 指定独立快照目录的绝对路径")
	}
	if !*stopped {
		return errors.New("请先确认旧网关和监督进程均已停止写入，再指定 -writers-stopped")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	counts, err := agentflow.ArchiveV2Snapshot(ctx, *dir)
	if err != nil {
		return err
	}
	fmt.Printf("候选库 runtime-v3.db 已生成。画布 %d，历史运行 %d，事件 %d，删除记录 %d，引用图片 %d。尚未替换运行库。\n",
		counts.Flows, counts.Runs, counts.Events, counts.Deleted, counts.Images)
	return nil
}
