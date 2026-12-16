package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"path/filepath"

	"comment-bridge/internal/danmakureview"
)

func runDanmakuWorker(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("review-danmaku", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dir := fs.String("queue-dir", "", "受限的本地弹幕队列目录")
	keyFile := fs.String("openai-api-key-file", "", "OpenAI API 密钥文件绝对路径")
	if fs.Parse(args) != nil || fs.NArg() != 0 || !filepath.IsAbs(*keyFile) {
		return errors.New("review-danmaku 参数无效")
	}
	queue, err := danmakureview.NewQueue(*dir)
	if err != nil {
		return errors.New("弹幕分析队列目录无效")
	}
	key, err := loadOpenAIKey(*keyFile)
	if err != nil {
		return err
	}
	if err := queue.WorkOnce(ctx, danmakureview.NewReviewer(key).Review); err != nil {
		return errors.New("弹幕分析任务处理失败")
	}
	return nil
}
