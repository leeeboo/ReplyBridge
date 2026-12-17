package commentbridge

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestViewerBeforeScopesIdentityAndHistory(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	at := time.Date(2026, 12, 17, 0, 1, 0, 0, viewerJapanTime)
	current := Comment{Platform: PlatformBilibili, AccountID: "a", ID: "9", AuthorID: "1", AuthorName: "name", ResourceID: "v", PublishedAt: at, Text: "current"}
	prior := func(id, video, uid string, minutes int) Comment {
		c := current
		c.ID, c.ResourceID, c.AuthorID, c.Text = id, video, uid, id
		c.PublishedAt = at.Add(time.Duration(minutes) * time.Minute)
		return c
	}
	record := func(comments ...Comment) {
		t.Helper()
		if err := s.RecordPoll(ctx, PlatformBilibili, "a", comments); err != nil {
			t.Fatal(err)
		}
	}
	before := func(c Comment) ViewerHistory {
		t.Helper()
		h, err := s.ViewerBefore(ctx, c)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	record(prior("1", "v", "1", -1), prior("2", "else", "2", -9), prior("3", "else", "1", 1), prior("4", "else", "1", 0), current)
	other := prior("5", "else", "1", -5)
	other.AccountID = "b"
	if err := s.RecordPoll(ctx, PlatformBilibili, "b", []Comment{other}); err != nil {
		t.Fatal(err)
	}
	if h := before(current); h != (ViewerHistory{}) {
		t.Fatalf("same thread, nickname, future or other account counted: %+v", h)
	}
	yesterday := prior("6", "v", "1", -3)
	yesterday.AuthorName = "old name"
	record(yesterday)
	if h := before(current); h != (ViewerHistory{}) {
		t.Fatalf("multiple days on the same video counted: %+v", h)
	}
	otherVideo := prior("7", "other", "1", -1)
	otherVideo.AuthorName = "old name"
	record(otherVideo)
	if h := before(current); h.Comments != 3 || h.Videos != 2 || h.PreviousText != "7" {
		t.Fatalf("other video: %+v", h)
	}
	for _, r := range []struct {
		id, status string
		offset     int
	}{{"ok", "sent", -2},
		{"failed", "failed", -1},
		{"unknown", "unknown", -1},
		{"later", "sent", 1}} {
		if _, err := s.DB().ExecContext(ctx, `INSERT INTO inbox VALUES(?, 'msg', '', 'group', 'member', ?)`, r.id, at.Add(time.Duration(r.offset)*time.Minute).UnixNano()); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DB().ExecContext(ctx, `INSERT INTO reply_jobs(action_id,inbound_message_id,feishu_message_id,platform,account_id,comment_id,text,status) VALUES(?,?,'msg','bilibili','a','6',?,?)`, r.id, r.id, r.id, r.status); err != nil {
			t.Fatal(err)
		}
	}
	if h := before(current); h.Replies != 1 || h.PreviousText != "6" || h.PreviousReply != "ok" || !h.PreviousAt.Equal(yesterday.PublishedAt) {
		t.Fatalf("wrong reply pairing: %+v", h)
	}
	for _, uid := range []string{"", "0", "a"} {
		current.AuthorID = uid
		if h := before(current); h != (ViewerHistory{}) {
			t.Fatal("invalid identity")
		}
	}
}

func TestAudienceAnnotationsOnlyAffectBilibiliNotification(t *testing.T) {
	for _, tc := range []struct {
		name           string
		platform       Platform
		fail, disabled bool
	}{
		{"annotated", PlatformBilibili, false, false},
		{"unavailable", PlatformBilibili, true, false},
		{"disabled", PlatformBilibili, false, true},
		{"youtube", PlatformYouTube, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testStore(t)
			ctx := t.Context()
			c := topComment()
			c.PublishedAt = time.Unix(1234567890, 0)
			if err := s.RecordPoll(ctx, tc.platform, "a", []Comment{c}); err != nil {
				t.Fatal(err)
			}
			c.RootID, c.ParentID, c.ID, c.ResourceID = "455", "455", "456", "43"
			c.PublishedAt = c.PublishedAt.Add(time.Minute)
			if err := s.RecordPoll(ctx, tc.platform, "a", []Comment{c}); err != nil {
				t.Fatal(err)
			}
			n := &likeNotifier{}
			b := Bridge{Store: s, Notifier: n, TargetChatID: "chat"}
			calls := 0
			if !tc.disabled {
				b.ReviewBilibiliPriority = func(_ context.Context, title, text string, reply bool) (Priority, error) {
					calls++
					if title != c.ResourceTitle || text != c.Text || !reply {
						t.Fatal("wrong input")
					}
					if tc.fail {
						return Priority{}, errors.New("timeout")
					}
					return Priority{Label: "值得回复", Reason: "询问活动"}, nil
				}
			}
			for range 2 {
				if err := b.NotifyOnce(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if len(n.comments) != 1 {
				t.Fatal("lost or repeated notification")
			}
			got := n.comments[0]
			enabled := tc.platform == PlatformBilibili && !tc.disabled
			if (calls == 1) != enabled || calls > 1 || (got.Viewer.Comments == 1 && got.Viewer.Videos == 1) != enabled || (got.Priority.Label != "") != (enabled && !tc.fail) || got.AutoLikeStatus != "" {
				t.Fatalf("unexpected annotations: %+v", got)
			}
		})
	}
}
