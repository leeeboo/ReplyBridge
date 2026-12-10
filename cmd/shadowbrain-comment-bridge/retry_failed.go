package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"comment-bridge/internal/commentbridge"
	"comment-bridge/internal/runlock"
)

func runRetryFailed(ctx context.Context, args []string, stdout io.Writer) error {
	if err := loadConfiguredEnv(); err != nil {
		return errors.New("加载环境配置失败")
	}
	fs := flag.NewFlagSet("retry-failed", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dbPath := fs.String("db", defaultString(strings.TrimSpace(os.Getenv("SHADOWBRAIN_COMMENT_BRIDGE_DB")), defaultDB), "SQLite 数据库路径")
	action := fs.String("action", "", "单个失败回复或点赞的 action ID")
	confirm := fs.Bool("confirm-not-executed", false, "已核对该动作没有到达平台")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || strings.TrimSpace(*dbPath) == "" || strings.TrimSpace(*action) == "" || !*confirm {
		return errors.New("retry-failed 参数无效；必须先确认该动作未在平台执行")
	}
	readonly, err := commentbridge.OpenReadOnly(*dbPath)
	if err != nil {
		return errors.New("无法只读打开评论桥接数据库")
	}
	jobs, err := readonly.ListTerminalJobs(ctx, commentbridge.JobFailed)
	_ = readonly.Close()
	if err != nil {
		return errors.New("无法读取失败动作")
	}
	var target *commentbridge.TerminalJob
	for i := range jobs {
		if jobs[i].ActionID == *action && (jobs[i].Kind == "reply" || jobs[i].Kind == "engagement") {
			target = &jobs[i]
			break
		}
	}
	if target == nil {
		return errors.New("指定动作不是失败的回复或点赞")
	}
	lock, err := runlock.Acquire(*dbPath)
	if err != nil {
		return errors.New("无法获取评论桥接数据库运行锁；请先停止服务")
	}
	defer lock.Close()
	store, err := commentbridge.Open(*dbPath)
	if err != nil {
		return errors.New("无法打开评论桥接数据库")
	}
	defer store.Close()
	ok, err := store.ResetUnsentFailedToPending(ctx, target.Kind, *action)
	if err != nil || !ok {
		return errors.New("无法恢复该动作；状态已改变或已有平台结果")
	}
	printTerminalJob(stdout, *target)
	fmt.Fprintln(stdout, "已将此单个未执行动作恢复为 pending。")
	return nil
}
