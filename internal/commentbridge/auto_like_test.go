package commentbridge

import (
	"context"
	"errors"
	"testing"
)

type likeNotifier struct {
	comments []Comment
	err      error
}

func (n *likeNotifier) NotifyComment(_ context.Context, c Comment, _ string) (string, error) {
	n.comments = append(n.comments, c)
	return "msg-" + c.ID, n.err
}

type likeAdapter struct {
	account string
	blocked bool
	calls   int
	err     error
	receipt string
	onLike  func()
}

func (a *likeAdapter) AccountID() string   { return a.account }
func (a *likeAdapter) Platform() Platform  { return PlatformBilibili }
func (a *likeAdapter) AutoLikeReady() bool { return !a.blocked }
func (a *likeAdapter) Engage(_ context.Context, c Comment, kind EngagementKind) (string, error) {
	a.calls++
	if a.onLike != nil {
		a.onLike()
	}
	if c.ID != "123" || kind != EngagementLike || c.AccountID != a.account || c.Platform != PlatformBilibili {
		return "", errors.New("wrong target or action")
	}
	return a.receipt, a.err
}

func topComment() Comment {
	return Comment{ID: "123", RootID: "123", ResourceID: "42", ResourceTitle: "Video", AuthorID: "77", Text: "Viewer feedback"}
}

func newLikeBridge(t *testing.T) (*Bridge, *likeAdapter, *likeNotifier) {
	t.Helper()
	s := testStore(t)
	n := &likeNotifier{}
	a := &likeAdapter{account: "a", receipt: "123"}
	src := &credentialSource{}
	b := &Bridge{Store: s, Sources: []CommentSource{src}, TargetChatID: "chat", Notifier: n,
		Engagers:           map[Platform]CommentEngager{PlatformBilibili: a},
		ReviewBilibiliLike: func(context.Context, string, string) (bool, error) { return true, nil }}
	if err := b.PollOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	src.comments = []Comment{topComment()}
	if err := b.PollOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	return b, a, n
}

func manualLike(msgID string) IncomingEngagement {
	return IncomingEngagement{EventID: "event", MessageID: msgID, UserID: "member", ExpectedChatID: "chat", ReactionType: "THUMBSUP"}
}

func TestAutoLikeEligibilityAndNoBackfill(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Comment)
	}{
		{"subreply", func(c *Comment) { c.ParentID = "123" }},
		{"other root", func(c *Comment) { c.RootID = "12" }},
		{"unknown root", func(c *Comment) { c.RootID = "" }},
		{"own", func(c *Comment) { c.AuthorID = "a" }},
		{"no author", func(c *Comment) { c.AuthorID = "" }},
		{"no video", func(c *Comment) { c.ResourceID = "0" }},
		{"empty", func(c *Comment) { c.Text = "  " }},
		{"youtube", func(c *Comment) { c.Platform = PlatformYouTube }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := topComment()
			c.Platform, c.AccountID = PlatformBilibili, "a"
			tc.change(&c)
			if autoLikeCandidate(c) {
				t.Fatal("ineligible comment accepted")
			}
		})
	}
	ctx := t.Context()
	src := &credentialSource{comments: []Comment{topComment()}}
	n := &likeNotifier{}
	b := Bridge{Store: testStore(t), Sources: []CommentSource{src}, TargetChatID: "chat", Notifier: n}
	review := func(context.Context, string, string) (bool, error) {
		t.Fatal("reviewed baseline or backlog")
		return false, nil
	}
	b.ReviewBilibiliLike = review
	if err := b.PollOnce(ctx); err != nil {
		t.Fatal(err)
	}
	b.ReviewBilibiliLike = nil
	c := topComment()
	c.ID, c.RootID = "124", "124"
	src.comments = append(src.comments, c)
	if err := b.PollOnce(ctx); err != nil {
		t.Fatal(err)
	}
	b.ReviewBilibiliLike = review
	if err := b.PollOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.NotifyOnce(ctx); err != nil {
		t.Fatal(err)
	}
	counts, err := b.Store.StatusCounts(ctx)
	if err != nil || len(counts.AutoLikes) != 0 || len(n.comments) != 1 || n.comments[0].ID != "124" || n.comments[0].AutoLikeStatus != "" {
		t.Fatalf("backfill: %+v %v", counts, err)
	}
}

func TestAutoLikeOutcomesAndManualDedup(t *testing.T) {
	for _, tc := range []struct {
		name           string
		status         JobStatus
		reviews, likes int
	}{
		{"sent", JobSent, 1, 1}, {"decline", AutoLikeSkipped, 1, 0}, {"timeout", AutoLikeUnavailable, 1, 0},
		{"cooldown", AutoLikeSkipped, 0, 0}, {"became blocked", AutoLikeSkipped, 1, 0},
		{"disabled", AutoLikeSkipped, 0, 0}, {"account changed", AutoLikeSkipped, 0, 0},
		{"lost receipt", JobUnknown, 1, 1}, {"uncertain", JobUnknown, 1, 1}, {"rejected", JobFailed, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			b, a, n := newLikeBridge(t)
			reviews := 0
			b.ReviewBilibiliLike = func(_ context.Context, title, text string) (bool, error) {
				reviews++
				if title != "Video" || text != "Viewer feedback" {
					t.Fatal("wrong input")
				}
				if tc.name == "timeout" {
					return true, context.DeadlineExceeded
				}
				if tc.name == "became blocked" {
					a.blocked = true
				}
				return tc.name != "decline", nil
			}
			switch tc.name {
			case "disabled":
				b.ReviewBilibiliLike = nil
			case "cooldown":
				a.blocked = true
			case "account changed":
				a.account = "other"
			case "lost receipt":
				a.receipt = ""
			case "uncertain":
				a.err = unknownErr{errors.New("lost response")}
			case "rejected":
				a.err = NewCredentialInvalidError(CredentialInvalidCSRF)
			}
			a.onLike = func() {
				counts, err := b.Store.StatusCounts(ctx)
				if err != nil || counts.AutoLikes[JobSending] != 1 || counts.Notifications[JobPending] != 1 || len(n.comments) != 0 {
					t.Fatalf("reservation or ordering: %+v %v", counts, err)
				}
			}
			for range 2 {
				if err := b.PollOnce(ctx); err != nil {
					t.Fatal(err)
				}
				if err := b.NotifyOnce(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if reviews != tc.reviews || a.calls != tc.likes || len(n.comments) != 1 || n.comments[0].AutoLikeStatus != tc.status {
				t.Fatalf("reviews=%d likes=%d notified=%+v", reviews, a.calls, n.comments)
			}
			if added, err := b.AcceptEngagement(ctx, manualLike("msg-123")); err != nil || added != (tc.likes == 0) {
				t.Fatalf("manual approval=%v err=%v", added, err)
			}
			counts, err := b.Store.StatusCounts(ctx)
			if err != nil || counts.AutoLikes[tc.status] != 1 || counts.Notifications[JobSent] != 1 || len(counts.EngagementFeedbacks) != 0 ||
				(tc.name == "rejected" && counts.CredentialAlerts[JobPending] != 1) {
				t.Fatalf("counts=%+v err=%v", counts, err)
			}
			if tc.status == JobFailed || tc.status == JobUnknown {
				jobs, err := b.Store.ListTerminalJobs(ctx, tc.status)
				if err != nil || len(jobs) != 1 || jobs[0].Kind != "auto_like" || jobs[0].FeishuMessageID != "msg-123" {
					t.Fatalf("jobs=%+v err=%v", jobs, err)
				}
				if ok, err := b.Store.ResetUnknownToPending(ctx, jobs[0].ActionID); ok || err != nil {
					t.Fatal("auto-like was reset")
				}
			}
		})
	}
}

func TestAutoLikeInterruptionDoesNotLoseNotificationOrReplay(t *testing.T) {
	for _, phase := range []string{"reviewing", "sending", "notification"} {
		t.Run(phase, func(t *testing.T) {
			ctx := t.Context()
			b, a, n := newLikeBridge(t)
			want := AutoLikeUnavailable
			if phase == "notification" {
				n.err = unknownErr{errors.New("lost")}
				if err := b.NotifyOnce(ctx); err != nil {
					t.Fatal(err)
				}
				jobs, err := b.Store.ListTerminalJobs(ctx, JobUnknown)
				if err != nil || len(jobs) != 1 || jobs[0].Kind != "notification" {
					t.Fatalf("jobs=%+v %v", jobs, err)
				}
				if ok, err := b.Store.ResetUnknownToPending(ctx, jobs[0].ActionID); !ok || err != nil {
					t.Fatal("notification reset failed")
				}
				n.err = nil
				want = JobSent
			} else {
				if j, err := b.Store.claimNotification(ctx, true); err != nil || j == nil {
					t.Fatal("review not reserved")
				}
				if phase == "sending" {
					if _, err := b.Store.db.Exec(`UPDATE auto_like_jobs SET status='sending'`); err != nil {
						t.Fatal(err)
					}
					want = JobUnknown
				}
			}
			if err := b.Store.RecoverSending(ctx); err != nil {
				t.Fatal(err)
			}
			calls := a.calls
			n.comments = nil
			b.ReviewBilibiliLike = func(context.Context, string, string) (bool, error) { t.Fatal("review replayed"); return false, nil }
			if err := b.NotifyOnce(ctx); err != nil {
				t.Fatal(err)
			}
			if a.calls != calls || len(n.comments) != 1 || n.comments[0].AutoLikeStatus != want {
				t.Fatalf("likes=%d notification=%+v", a.calls, n.comments)
			}
		})
	}
}

func TestEarlierManualLikeWinsDuringAutoReview(t *testing.T) {
	ctx := t.Context()
	b, a, n := newLikeBridge(t)
	b.ReviewBilibiliLike = func(context.Context, string, string) (bool, error) {
		if _, err := b.Store.db.Exec(`INSERT INTO feishu_messages VALUES('existing','chat','bilibili','a','123')`); err != nil {
			t.Fatal(err)
		}
		if added, err := b.AcceptEngagement(ctx, manualLike("existing")); !added || err != nil {
			t.Fatal("existing approval missing")
		}
		return true, nil
	}
	if err := b.NotifyOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if a.calls != 0 || len(n.comments) != 1 || n.comments[0].AutoLikeStatus != AutoLikeSkipped {
		t.Fatal("auto-like duplicated manual approval")
	}
}
