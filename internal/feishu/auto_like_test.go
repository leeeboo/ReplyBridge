package feishu

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"comment-bridge/internal/bili"
	"comment-bridge/internal/commentbridge"
	"comment-bridge/internal/openailike"
)

// Exercise the real parsers, request builders, SQLite state and outgoing
// notification payload. All HTTP calls are intercepted in process.
func TestBilibiliAutoLikeToFeishu(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		checkIn    bool
	}{
		{"creator feedback", "Feedback", false},
		{"first comment", "第一", true},
		{"front row", "前排[打call]", true},
		{"viewer check-in", "打卡", true},
		{"training check-in", "晨跑5公里完成", true},
		{"race check-in", "首马跑到30公里退赛了", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testBilibiliAutoLikeToFeishu(t, tc.text, tc.checkIn)
		})
	}
}

func testBilibiliAutoLikeToFeishu(t *testing.T, text string, checkIn bool) {
	ctx := t.Context()
	store, err := commentbridge.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	var polls, reviews, likes, unlikes int
	http.DefaultTransport = identityRoundTrip(func(r *http.Request) (*http.Response, error) {
		var body string
		switch r.URL.Host + r.URL.Path {
		case "api.bilibili.com/x/v2/reply/up/fulllist":
			polls++
			body = `{"code":0,"data":{"list":[]}}`
			if polls > 1 {
				body = `{"code":0,"data":{"list":[
				  {"rpid":123,"oid":456,"root":0,"parent":0,"ctime":1,"member":{"mid":9,"uname":"Viewer"},"archive":{"title":"Video"},"content":{"message":"` + text + `"},"rcount":1,
				   "replies":[{"rpid":124,"ctime":2,"member":{"mid":8},"content":{"message":"Child"}}]},
				  {"rpid":125,"oid":456,"ctime":3,"member":{"mid":42},"content":{"message":"Creator"}},
				  {"rpid":126,"oid":456,"ctime":4,"parent_rpid_str":"123","member":{"mid":7},"content":{"message":"Reply"}}
				]}}`
			}
		case "api.openai.com/v1/responses":
			reviews++
			data, err := io.ReadAll(r.Body)
			if err != nil || r.Header.Get("Cookie") != "" || !strings.Contains(string(data), text) || strings.Contains(string(data), "Viewer") {
				t.Fatal("wrong review input")
			}
			answer := `{"personal_check_in":false,"to_creator":true,"worth_liking":true}`
			if checkIn {
				answer = `{"personal_check_in":true,"to_creator":false,"worth_liking":false}`
			}
			body = fmt.Sprintf(`{"status":"completed","output":[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":%q}]}]}`, answer)
		case "api.bilibili.com/x/v2/reply/action":
			if reviews != 1 || r.Method != "POST" || r.Header.Get("Authorization") != "" || r.FormValue("rpid") != "123" || r.FormValue("oid") != "456" {
				t.Fatal("unexpected like target or sequence")
			}
			switch r.FormValue("action") {
			case "1":
				likes++
			case "0":
				unlikes++
			default:
				t.Fatal("invalid action")
			}
			body = `{"code":0}`
		default:
			t.Fatal("unexpected request")
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	stop, err := commentbridge.NewBilibiliRiskStop(store, func(context.Context, string, string) (string, error) { return "alert", nil })
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 16, 10, 59, 59, 0, time.UTC) // 19:59:59 in Japan
	client, err := bili.NewClient(bili.Config{RiskStop: stop, Gate: bili.NewRequestGate(bili.GateConfig{Disabled: true}), Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	client.SetCredential(bili.Credential{Cookies: map[string]string{"DedeUserID": "42", "SESSDATA": "test", "bili_jct": "csrf"}})
	adapter := bili.NewCommentAdapter(client, "42")
	bot := newTestClient(t)
	bridge := commentbridge.Bridge{Store: store, Notifier: bot, TargetChatID: "chat-1", Sources: []commentbridge.CommentSource{adapter},
		ReviewBilibiliLike: openailike.New("test-key").Review, Engagers: map[commentbridge.Platform]commentbridge.CommentEngager{commentbridge.PlatformBilibili: adapter}}
	for range 3 {
		if err := bridge.PollOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"123", "124", "126"} {
		sender := &fakeSender{messageID: "msg-" + id}
		bot.sender = sender
		if err := bridge.NotifyOnce(ctx); err != nil {
			t.Fatal(err)
		}
		var content struct{ Text string }
		if err := json.Unmarshal([]byte(sender.message.Content), &content); err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(content.Text, "💬 新评论 · 👍 已自动点赞\n") != (id == "123") || strings.Contains(content.Text, "给本消息添加") == (id == "123") ||
			strings.Contains(content.Text, "👎 可取消自动点赞") != (id == "123") {
			t.Fatalf("wrong notification for %s: %s", id, content.Text)
		}
	}
	counts, err := store.StatusCounts(ctx)
	if err != nil || reviews != 1 || likes != 1 || counts.Notifications[commentbridge.JobSent] != 3 || counts.Notifications[commentbridge.JobPending] != 0 {
		t.Fatalf("reviews=%d likes=%d err=%v", reviews, likes, err)
	}
	if ok, err := bridge.AcceptReply(ctx, commentbridge.IncomingReply{MessageID: "in", ParentMessageID: "msg-123", ChatID: "chat-1", UserID: "member", Text: "reply"}); !ok || err != nil {
		t.Fatal("auto-like lost reply mapping")
	}
	transport := &fakeReplyTransport{messageID: "result"}
	bot.replies, bridge.MessageReplier = transport, bot
	react := func(id, msg, user, emoji string) {
		t.Helper()
		event := reactionEvent(id, msg, "user", user, emoji, strconv.FormatInt(time.Now().UnixMilli(), 10))
		if err := bot.HandleReactionCreated(ctx, event, &bridge); err != nil {
			t.Fatal(err)
		}
		for _, work := range []func(context.Context) error{bridge.EngagementOnce, bridge.ModerationOnce, bridge.BotCommandOnce} {
			if err := work(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	react("up", "msg-123", "ou_allowed", "THUMBSUP")
	react("stranger", "msg-123", "other", "ThumbsDown")
	react("unmapped", "other", "ou_allowed", "ThumbsDown")
	if unlikes != 0 || likes != 1 || transport.reply.ParentMessageID != "" {
		t.Fatal("thumbs-up or invalid reaction caused an action")
	}
	now = now.Add(time.Second) // Manual unlike remains available at 20:00.
	react("down", "msg-123", "ou_allowed", "ThumbsDown")
	if unlikes != 1 || transport.reply.ParentMessageID != "msg-123" || !strings.Contains(transport.reply.Content, "已取消这条 B站评论的自动点赞") {
		t.Fatal("missing unlike or incorrect Feishu receipt")
	}
	react("down", "msg-123", "ou_allowed", "ThumbsDown")
	react("again", "msg-123", "ou_allowed", "ThumbsDown")
	react("later", "msg-123", "ou_allowed", "THUMBSUP")
	react("on-result", "result", "ou_allowed", "ThumbsDown")
	counts, err = store.StatusCounts(ctx)
	if err != nil || likes != 1 || unlikes != 1 || reviews != 1 || counts.BotCommands[commentbridge.JobSent] != 1 ||
		counts.Moderations[commentbridge.JobSent] != 1 || len(counts.Engagements) != 0 {
		t.Fatalf("unexpected replay or prompt: likes=%d unlikes=%d counts=%+v err=%v", likes, unlikes, counts, err)
	}
	if err := stop.BeginRequest(ctx); err != nil {
		t.Fatal(err)
	}
	_ = stop.EndRequest(true, 429, 0)
	if adapter.AutoLikeReady() {
		t.Fatal("auto-likes allowed during risk stop")
	}
}

func TestAutoLikeMessageOutcomes(t *testing.T) {
	for _, tc := range []struct {
		status commentbridge.JobStatus
		label  string
		manual bool
	}{
		{commentbridge.JobSent, "👍 已自动点赞", false},
		{commentbridge.JobUnknown, "自动点赞结果不确定", false},
		{commentbridge.JobFailed, "自动点赞失败", false},
		{commentbridge.AutoLikeUnavailable, "AI 判断未完成", true},
		{commentbridge.AutoLikeSkipped, "给本消息添加", true},
		{commentbridge.AutoUnlikePending, "正在取消自动点赞", false},
		{commentbridge.AutoUnlikeSent, "已取消自动点赞", false},
		{commentbridge.AutoUnlikeFailed, "取消自动点赞失败", false},
		{commentbridge.AutoUnlikeUnknown, "取消自动点赞的结果不确定", false},
	} {
		c := commentbridge.Comment{Platform: commentbridge.PlatformBilibili, AutoLikeStatus: tc.status, Text: strings.Repeat("a", 5000)}
		text := notificationText(c)
		if !strings.Contains(text, tc.label) || strings.Contains(text, "已自动点赞") != (tc.status == commentbridge.JobSent) || strings.Contains(text, "给本消息添加") != tc.manual || utf8.RuneCountInString(text) > maxNotificationRunes {
			t.Errorf("bad status label %s", tc.status)
		}
		c.Platform = commentbridge.PlatformYouTube
		if got := notificationText(c); strings.Contains(got, "已自动点赞") || !strings.Contains(got, "官方 API 不支持自动点赞") {
			t.Fatal("YouTube changed")
		}
	}
}

func TestAudienceNotificationContext(t *testing.T) {
	c := commentbridge.Comment{
		Platform: commentbridge.PlatformBilibili, AutoLikeStatus: commentbridge.JobSent, AuthorName: "某观众", IsChargePlus: true,
		Text: strings.Repeat("文", 4000), Priority: commentbridge.Priority{Label: "值得回复", Reason: "具体问题"},
		Viewer: commentbridge.ViewerHistory{Comments: 4, Videos: 3, Replies: 1, PreviousAt: time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC), PreviousText: "上一条\n留言", PreviousReply: "答复"},
	}
	got := notificationText(c)
	for _, v := range []string{"🔔 重要评论 · 值得回复 · 👍 已自动点赞", "关注原因：具体问题", "某观众 ⚡充电会员 · 老观众", "3 个视频下留言 4 条", "回复过 1 次", "2026-11-03 留言：上一条 留言", "当时回复：答复", "评论：文", "👎"} {
		if !strings.Contains(got, v) {
			t.Fatalf("missing %q", v)
		}
	}
	if utf8.RuneCountInString(got) > maxNotificationRunes {
		t.Fatal("notification too long")
	}
	c.Platform = commentbridge.PlatformYouTube
	got = notificationText(c)
	if strings.Contains(got, "老观众") || strings.Contains(got, "重要评论") || strings.Contains(got, "答复") {
		t.Fatal("unexpected Bilibili history")
	}
}
