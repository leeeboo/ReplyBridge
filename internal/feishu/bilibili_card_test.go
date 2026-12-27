package feishu

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"comment-bridge/internal/commentbridge"
)

type testCard struct {
	Schema string
	Config struct{ Summary struct{ Content string } }
	Body   struct{ Elements []testElement }
}

type testElement struct {
	Tag  string
	Text struct {
		Tag, Content string
		Color        string `json:"text_color"`
		Lines        int
	}
	Action struct {
		MultiURL struct{ URL string } `json:"multi_url"`
	}
	Columns, Elements []testElement
	Expanded          bool
	Header            struct{ Title struct{ Content string } }
}

func decodeCommentCard(t *testing.T, message outgoingMessage) testCard {
	t.Helper()
	var card testCard
	if err := json.Unmarshal([]byte(message.Content), &card); err != nil {
		t.Fatal(err)
	}
	if message.MsgType != "interactive" || card.Schema != "2.0" || len(card.Body.Elements) < 3 {
		t.Fatal("expected a Bilibili card with the current comment, viewer and public-reply hint")
	}
	return card
}

func sendCommentCard(t *testing.T, c commentbridge.Comment) testCard {
	t.Helper()
	client := newTestClient(t)
	fake := &fakeSender{messageID: "om_123"}
	client.sender = fake
	got, err := client.NotifyComment(t.Context(), c, "action-1")
	if err != nil || got != "om_123" || fake.message.ChatID != "chat-1" || fake.message.UUID != "action-1" {
		t.Fatalf("NotifyComment() = %q, %v", got, err)
	}
	return decodeCommentCard(t, fake.message)
}

func TestNotifyComment(t *testing.T) {
	c := commentbridge.Comment{
		Platform: commentbridge.PlatformBilibili, AuthorName: "作者", Text: "今天跑了 10 公里！",
		ResourceTitle: "视频", ResourceURL: "https://www.bilibili.com/video/av123?t=7#reply42",
	}
	card := sendCommentCard(t, c)
	rows := card.Body.Elements
	if len(rows) != 3 || rows[0].Text.Content != c.Text || card.Config.Summary.Content != c.Text || rows[1].Text.Content != c.AuthorName {
		t.Fatal("ordinary comment should lead both card and chat preview, with no boilerplate or empty panel")
	}
	if rows[2].Tag != "column_set" || len(rows[2].Columns) != 2 {
		t.Fatal("expected a single video and reply-hint row")
	}
	video, hint := rows[2].Columns[0], rows[2].Columns[1]
	if video.Action.MultiURL.URL != c.ResourceURL || video.Elements[0].Text.Content != "↗ 视频" || video.Elements[0].Text.Lines != 1 ||
		hint.Action.MultiURL.URL != "" || hint.Elements[0].Text.Content != "引用回复公开 · 文字 -1 发起删除" {
		t.Fatal("only the short video title should open the original URL")
	}
	c.AuthorName = strings.Repeat("名", 105)
	c.IsChargePlus = true
	author := sendCommentCard(t, c).Body.Elements[1].Text.Content
	if utf8.RuneCountInString(author) != 100 || !strings.HasSuffix(author, "… ⚡充电会员") {
		t.Fatal("long author name must preserve the confirmed membership label")
	}
}

func TestAudienceNotificationContext(t *testing.T) {
	c := commentbridge.Comment{
		Platform: commentbridge.PlatformBilibili, AutoLikeStatus: commentbridge.JobSent, AuthorName: "某观众", IsChargePlus: true,
		Text: "赛前还跑长距离吗？", Priority: commentbridge.Priority{Label: "值得回复", Reason: "具体问题"},
		Viewer: commentbridge.ViewerHistory{Comments: 4, Videos: 3, Replies: 1, PreviousAt: time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC), PreviousText: "上一条\n留言", PreviousReply: "答复"},
	}
	card := sendCommentCard(t, c)
	rows := card.Body.Elements
	if len(rows) != 4 || rows[0].Text.Content != "🔔 值得回复｜"+c.Text || card.Config.Summary.Content != rows[0].Text.Content ||
		rows[1].Text.Content != "某观众 ⚡充电会员 · 老观众 · 👍 已自动点赞（👎 撤赞）" || rows[2].Text.Content != "引用回复公开 · 文字 -1 发起删除" {
		t.Fatal("priority and current comment should precede author and status")
	}
	panel := rows[3]
	if panel.Tag != "collapsible_panel" || panel.Expanded || panel.Header.Title.Content != "关注原因 · 互动记录" || len(panel.Elements) != 2 {
		t.Fatal("context must be in one closed panel")
	}
	if panel.Elements[0].Text.Content != "AI 提醒 · 具体问题" || panel.Elements[1].Text.Content != "此前在 3 个视频下留言 4 条，通过回声桥回复过 1 次\n2026-11-03 留言 · 上一条 留言\n当时回复 · 答复" {
		t.Fatal("missing history or priority reason")
	}
	c.Platform = commentbridge.PlatformYouTube
	if got := notificationText(c); strings.Contains(got, "老观众") || strings.Contains(got, "值得回复") || strings.Contains(got, "答复") {
		t.Fatal("unexpected Bilibili history")
	}
}

func TestBilibiliLongCommentPreservesOriginalInPanel(t *testing.T) {
	for _, body := range []string{strings.Repeat("跑", 100) + "🏃", "第一行\n第二行\n第三行\n第四行", strings.Repeat("评", 4000)} {
		rows := sendCommentCard(t, commentbridge.Comment{Platform: commentbridge.PlatformBilibili, Text: body}).Body.Elements
		if len(rows) != 4 || utf8.RuneCountInString(rows[0].Text.Content) > 100 || strings.Contains(rows[0].Text.Content, "\n") ||
			!rows[3].Expanded || rows[3].Header.Title.Content != "评论原文" || rows[3].Elements[0].Text.Content != clampRunesWithin(body, maxNotificationRunes-utf8.RuneCountInString("昵称未知")) {
			t.Fatal("expected a short preview with the bounded original in an open panel")
		}
	}
}

func TestBilibiliCardDoesNotInterpretUntrustedMarkupOrLinks(t *testing.T) {
	const text = `<at id=all></at>[点击](https://untrusted.test)`
	for _, raw := range []string{"https://www.bilibili.com.evil.test/x", "http://www.bilibili.com", "https://user@www.bilibili.com", "javascript:alert(1)"} {
		c := commentbridge.Comment{Platform: commentbridge.PlatformBilibili, Text: text, AuthorName: text, ResourceTitle: text, ResourceURL: raw, Viewer: commentbridge.ViewerHistory{Comments: 1, PreviousText: text}}
		rows := sendCommentCard(t, c).Body.Elements
		video := rows[2].Columns[0]
		if video.Action.MultiURL.URL != "" {
			t.Fatal("unsafe video URL became an action")
		}
		for _, item := range []testElement{rows[0], rows[1], video.Elements[0], rows[3].Elements[0]} {
			if item.Text.Tag != "plain_text" || !strings.Contains(item.Text.Content, text) {
				t.Fatal("external text must stay literal")
			}
		}
	}
}

func TestBilibiliCardFitsMessageLimitAfterEscaping(t *testing.T) {
	// Both the card and the outer SDK request are JSON-encoded.
	for _, ch := range []string{"文", "🏃", "<", "\x01"} {
		long := strings.Repeat(ch, 5000)
		c := commentbridge.Comment{
			Platform: commentbridge.PlatformBilibili, AuthorName: long, Text: long, ResourceTitle: long,
			ResourceURL: "https://www.bilibili.com/video/av123?" + strings.Repeat("&", 950), AutoLikeStatus: commentbridge.JobUnknown,
			Priority: commentbridge.Priority{Label: "值得回复", Reason: long},
			Viewer:   commentbridge.ViewerHistory{Comments: 4, Videos: 3, Replies: 1, PreviousText: long, PreviousReply: long},
		}
		sender := &fakeSender{messageID: "msg"}
		bot := newTestClient(t)
		bot.sender = sender
		if _, err := bot.NotifyComment(t.Context(), c, "action"); err != nil {
			t.Fatal(err)
		}
		body, err := json.Marshal(sender.message)
		if err != nil {
			t.Fatal(err)
		}
		if len(body) > 30*1024-256 {
			t.Errorf("insufficient room in 30 KiB SDK request for %q: %d bytes", ch, len(body))
		}
	}
}
