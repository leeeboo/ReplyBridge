package feishu

import (
	"cmp"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"

	"comment-bridge/internal/commentbridge"
)

// Keep the current comment, public-reply warning and action outcomes outside
// the panel. The panel expands locally and never sends a bot command.
func bilibiliCommentCard(c commentbridge.Comment) map[string]any {
	author := cmp.Or(singleLine(c.AuthorName, 100), "昵称未知")
	if c.IsChargePlus {
		const member = " ⚡充电会员"
		author = clampRunesWithin(author, 100-utf8.RuneCountInString(member)) + member
	}
	var history, reason string
	if c.Viewer.Comments > 0 {
		author += " · 老观众"
		history = viewerContext(c.Viewer)
	}
	status, alert := bilibiliLikeStatus(c.AutoLikeStatus)
	if status != "" {
		author += " · " + status
	}
	priority := singleLine(c.Priority.Label, 12)
	if priority != "" {
		priority = "🔔 " + priority + "｜"
		if r := singleLine(c.Priority.Reason, 40); r != "" {
			reason = "AI 提醒 · " + r
		}
	}
	title, link := singleLine(c.ResourceTitle, 200), bilibiliVideoLink(c.ResourceURL)
	// The SDK escapes the entire card JSON a second time. Budget all variable
	// content together, leaving room for markup and the two short previews.
	remaining := maxNotificationRunes - utf8.RuneCountInString(author+alert+priority+reason+history+title+link)
	body := cmp.Or(clampRunesWithin(c.Text, remaining), "（未获取到评论正文）")
	const previewRunes = 100
	var sections []string
	var details []any
	if utf8.RuneCountInString(body) > previewRunes || strings.Count(body, "\n") > 2 {
		sections = append(sections, "评论原文")
		details = append(details, cardText(body, "normal", "default"))
		body = clampRunesWithin(strings.Join(strings.Fields(body), " "), previewRunes)
	}
	if reason != "" {
		sections = append(sections, "关注原因")
		details = append(details, cardText(reason, "normal", "grey"))
	}
	if history != "" {
		sections = append(sections, "互动记录")
		details = append(details, cardText(history, "normal", "grey"))
	}
	body = priority + body
	elements := []any{cardText(body, "large", "default"), cardText(author, "notation", "grey")}
	if alert != "" {
		elements = append(elements, cardText(alert, "normal", "red"))
	}
	elements = append(elements, videoAndReplyHint(title, link))
	if len(details) != 0 {
		elements = append(elements, map[string]any{
			// Keep long comments readable without another click. The compact
			// headline remains scannable while the full text is immediately visible.
			"tag": "collapsible_panel", "expanded": strings.Contains(sections[0], "评论原文"),
			"header": map[string]any{
				"title":         map[string]string{"tag": "plain_text", "content": strings.Join(sections, " · ")},
				"icon":          map[string]string{"tag": "standard_icon", "token": "down-small-ccm_outlined", "size": "16px 16px"},
				"icon_position": "follow_text",
			},
			"elements": details,
		})
	}
	return map[string]any{
		"schema": "2.0",
		"config": map[string]any{
			"width_mode": "compact",
			"summary":    map[string]string{"content": singleLine(body, 64)},
		},
		"body": map[string]any{"padding": "10px 12px", "vertical_spacing": "4px", "elements": elements},
	}
}

// Text from viewers, the video and the reviewer must never be interpreted as
// markup, mentions or links. Only the video column has an explicit URL action.
type cardParagraph struct {
	Tag  string `json:"tag"`
	Text struct {
		Tag     string `json:"tag"`
		Content string `json:"content"`
		Size    string `json:"text_size"`
		Color   string `json:"text_color"`
		Lines   int    `json:"lines,omitzero"`
	} `json:"text"`
}

func cardText(content, size, color string) cardParagraph {
	p := cardParagraph{Tag: "div"}
	p.Text.Tag = "plain_text"
	p.Text.Content, p.Text.Size, p.Text.Color = content, size, color
	return p
}

func bilibiliVideoLink(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil ||
		(u.Hostname() != "bilibili.com" && !strings.HasSuffix(u.Hostname(), ".bilibili.com")) {
		return ""
	}
	if link := u.String(); len(link) <= 1000 {
		return link
	}
	return ""
}

func videoAndReplyHint(title, link string) any {
	hint := cardText("引用回复公开 · “"+commentbridge.BilibiliDeleteText+"”需确认", "notation", "grey")
	if title == "" && link == "" {
		return hint
	}
	video := map[string]any{"tag": "column", "width": "weighted", "weight": 1}
	color := "grey"
	if link != "" {
		video["action"] = map[string]any{"multi_url": map[string]string{"url": link}}
		title, color = "↗ "+cmp.Or(title, "打开视频"), "blue"
	}
	label := cardText(title, "notation", color)
	label.Text.Lines = 1
	video["elements"] = []any{label}
	return map[string]any{
		"tag": "column_set", "columns": []any{
			video, map[string]any{"tag": "column", "width": "auto", "elements": []any{hint}},
		},
	}
}

func viewerContext(h commentbridge.ViewerHistory) string {
	text := fmt.Sprintf("此前在 %d 个视频下留言 %d 条", h.Videos, h.Comments)
	if h.Replies > 0 {
		text += fmt.Sprintf("，通过回声桥回复过 %d 次", h.Replies)
	}
	if h.PreviousText != "" {
		text += "\n" + h.PreviousAt.Format("2006-01-02") + " 留言 · " + singleLine(h.PreviousText, 80)
		if h.PreviousReply != "" {
			text += "\n当时回复 · " + singleLine(h.PreviousReply, 80)
		}
	}
	return text
}

func bilibiliLikeStatus(status commentbridge.JobStatus) (note, alert string) {
	switch status {
	case commentbridge.JobSent:
		return "👍 已自动点赞（👎 撤赞）", ""
	case commentbridge.AutoUnlikePending:
		return "正在取消自动点赞", ""
	case commentbridge.AutoUnlikeSent:
		return "已取消自动点赞", ""
	case commentbridge.AutoUnlikeFailed:
		return "", "取消自动点赞失败，请到 B站手动处理"
	case commentbridge.AutoUnlikeUnknown:
		return "", "取消自动点赞的结果不确定，请到 B站核对"
	case commentbridge.JobUnknown:
		return "", "自动点赞结果不确定，请到 B站核对，不会自动重试"
	case commentbridge.JobFailed:
		return "", "自动点赞失败，请到 B站手动处理"
	case commentbridge.AutoLikeUnavailable:
		return "AI 判断未完成，可手动 👍", ""
	default:
		return "", ""
	}
}
