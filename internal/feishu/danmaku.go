package feishu

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"comment-bridge/internal/commentbridge"
)

func (c *Client) NotifyDanmaku(ctx context.Context, items []commentbridge.Danmaku, findings []commentbridge.DanmakuFinding, actionID string) (string, error) {
	if actionID == "" || len(findings) == 0 {
		return "", errors.New("danmaku alert is empty")
	}
	if err := commentbridge.ValidateDanmakuReview(items, commentbridge.DanmakuReview{Findings: findings}); err != nil {
		return "", err
	}
	byID := make(map[string]commentbridge.Danmaku, len(items))
	for _, item := range items {
		byID[item.ID] = item
	}
	// Rich-text text elements cannot turn an untrusted <at> into a mention.
	var rows [][]map[string]string
	for _, f := range findings[:min(len(findings), 10)] {
		item := byID[f.ID]
		u, err := url.Parse(item.VideoURL)
		if err != nil || u.Scheme != "https" || u.Host != "www.bilibili.com" || u.User != nil {
			return "", errors.New("invalid danmaku video URL")
		}
		location := fmt.Sprintf("%d:%02d · %s", item.PositionMS/60000, item.PositionMS/1000%60, cmp.Or(singleLine(item.VideoTitle, 32), "打开视频"))
		rows = append(rows,
			[]map[string]string{{"tag": "text", "text": commentbridge.DanmakuCategoryLabel(f.Category) + "｜" + singleLine(item.Text, 240)}},
			[]map[string]string{
				{"tag": "a", "text": location, "href": item.VideoURL},
				{"tag": "text", "text": "　AI 判断 · " + singleLine(f.Reason, 80)},
			},
		)
	}
	if len(findings) > 10 {
		rows = append(rows, []map[string]string{{"tag": "text", "text": fmt.Sprintf("另有 %d 条待复核，完整结果保存在本机。", len(findings)-10)}})
	}
	title := fmt.Sprintf("⚠️ %d 条弹幕待复核", len(findings))
	content, err := json.Marshal(map[string]any{"zh_cn": map[string]any{"title": title, "content": rows}})
	if err != nil {
		return "", errors.New("encode danmaku alert")
	}
	id, definite, err := c.sender.Send(ctx, outgoingMessage{ChatID: c.config.ChatID, MsgType: "post", Content: string(content), UUID: feishuUUID(actionID)})
	if err != nil && !definite {
		return "", unknownOutcome{cause: errors.New("danmaku alert delivery outcome is unknown")}
	}
	if err != nil {
		return "", errors.New("danmaku alert rejected")
	}
	if strings.TrimSpace(id) == "" {
		return "", unknownOutcome{cause: errors.New("danmaku alert has no message ID")}
	}
	return id, nil
}
