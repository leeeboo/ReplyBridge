package feishu

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"

	"comment-bridge/internal/commentbridge"
)

func TestDanmakuAlertHasNoMentionsAndKeepsUncertainDelivery(t *testing.T) {
	fake := &fakeSender{messageID: "dm-alert"}
	c := &Client{config: Config{ChatID: "target"}, sender: fake}
	items := []commentbridge.Danmaku{{ID: "1", Text: `<at user_id="all">所有人</at>`, VideoTitle: "视频", VideoURL: "https://www.bilibili.com/video/av1?t=1", PositionMS: 1000}}
	findings := []commentbridge.DanmakuFinding{{ID: "1", Category: "provocation", Reason: "疑似引战"}}
	id, e := c.NotifyDanmaku(t.Context(), items, findings, "action")
	if e != nil || id != "dm-alert" {
		t.Fatal(id, e)
	}
	if fake.message.ChatID != "target" || fake.message.MsgType != "post" || fake.message.UUID != feishuUUID("action") {
		t.Fatal(fake.message)
	}
	var content struct {
		ZH struct {
			Title   string
			Content [][]map[string]string `json:"content"`
		} `json:"zh_cn"`
	}
	if e := json.Unmarshal([]byte(fake.message.Content), &content); e != nil {
		t.Fatal(e)
	}
	for _, row := range content.ZH.Content {
		for _, element := range row {
			if element["tag"] == "at" {
				t.Fatal("unwanted mention")
			}
		}
	}
	rows := content.ZH.Content
	if content.ZH.Title != "⚠️ 1 条弹幕待复核" || len(rows) != 2 ||
		rows[0][0]["text"] != "疑似引战｜"+items[0].Text ||
		rows[1][0]["tag"] != "a" || rows[1][0]["href"] != items[0].VideoURL || rows[1][0]["text"] != "0:01 · 视频" ||
		!strings.Contains(rows[1][1]["text"], findings[0].Reason) {
		t.Fatal("expected the flagged text first, then a timestamped video link and reason")
	}
	fake.err = errors.New("timeout")
	if _, e := c.NotifyDanmaku(t.Context(), items, findings, "action"); !commentbridge.IsUnknownOutcome(e) {
		t.Fatal("uncertain notification was retryable")
	}
}

func TestDanmakuCompactBatchRetainsCountAndLimit(t *testing.T) {
	fake := &fakeSender{messageID: "dm-alert"}
	c := &Client{config: Config{ChatID: "target"}, sender: fake}
	var items []commentbridge.Danmaku
	var findings []commentbridge.DanmakuFinding
	for n := range 12 {
		id := strconv.Itoa(n + 1)
		items = append(items, commentbridge.Danmaku{
			ID: id, Text: "反馈" + id + "\n" + strings.Repeat("<", 300),
			VideoURL: "https://www.bilibili.com/video/av1?t=192", VideoTitle: strings.Repeat(">", 50), PositionMS: 192000,
		})
		findings = append(findings, commentbridge.DanmakuFinding{ID: id, Category: "video_problem", Reason: strings.Repeat("&", 100)})
	}
	if _, err := c.NotifyDanmaku(t.Context(), items, findings, "batch"); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(fake.message)
	if err != nil || len(body) > 30*1024-256 {
		t.Fatalf("oversized batch: %d bytes, %v", len(body), err)
	}
	content := fake.message.Content
	if !strings.Contains(content, "12 条弹幕待复核") || strings.Count(content, "3:12 · ") != 10 ||
		strings.Contains(content, "反馈11") || !strings.Contains(content, "另有 2 条待复核") {
		t.Fatal("batch must show the total and the first ten findings")
	}
}
