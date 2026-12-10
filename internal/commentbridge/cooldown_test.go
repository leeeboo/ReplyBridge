package commentbridge

import "testing"

type deferredReplier struct {
	fakeReplier
	deferred bool
}

func (r *deferredReplier) WritesDeferred() bool { return r.deferred }

type deferredEngager struct {
	fakeEngager
	deferred bool
}

func (e *deferredEngager) WritesDeferred() bool { return e.deferred }

func TestReadCooldownPreservesRepliesWithoutBlockingYouTube(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	for _, p := range []Platform{PlatformBilibili, PlatformYouTube} {
		message := string(p) + "-notice"
		prepareMappedNotification(t, s, p, "a", message)
		if added, err := s.AcceptReply(ctx, IncomingReply{MessageID: string(p) + "-reply", ParentMessageID: message, ChatID: "chat-1", Text: "approved reply"}); err != nil || !added {
			t.Fatalf("accept %s: %v, %v", p, added, err)
		}
	}
	bili := &deferredReplier{deferred: true}
	youtube := &fakeReplier{}
	b := Bridge{Store: s, Repliers: map[Platform]CommentReplier{PlatformBilibili: bili, PlatformYouTube: youtube}}
	for range 3 {
		if err := b.ReplyOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	counts, err := s.StatusCounts(ctx)
	if err != nil || counts.Replies[JobPending] != 1 || counts.Replies[JobSent] != 1 || bili.calls != 0 || youtube.calls != 1 {
		t.Fatalf("cooldown: counts=%#v bili=%d youtube=%d err=%v", counts, bili.calls, youtube.calls, err)
	}
	bili.deferred = false
	for range 2 {
		if err := b.ReplyOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	counts, err = s.StatusCounts(ctx)
	if err != nil || counts.Replies[JobSent] != 2 || counts.Replies[JobPending] != 0 || bili.calls != 1 {
		t.Fatalf("recovery: counts=%#v calls=%d err=%v", counts, bili.calls, err)
	}
}

func TestReadCooldownPreservesLikesUntilRecovery(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	prepareMappedNotification(t, s, PlatformBilibili, "a", "notice")
	if added, err := s.AcceptEngagement(ctx, IncomingEngagement{EventID: "like", MessageID: "notice", UserID: "member", ExpectedChatID: "chat-1", ReactionType: "THUMBSUP"}); err != nil || !added {
		t.Fatalf("accept: %v %v", added, err)
	}
	engager := &deferredEngager{deferred: true}
	b := Bridge{Store: s, Engagers: map[Platform]CommentEngager{PlatformBilibili: engager}}
	for range 3 {
		if err := b.EngagementOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	counts, err := s.StatusCounts(ctx)
	if err != nil || counts.Engagements[JobPending] != 1 || engager.calls != 0 {
		t.Fatalf("cooldown: counts=%#v calls=%d err=%v", counts, engager.calls, err)
	}
	engager.deferred = false
	for range 2 {
		if err := b.EngagementOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	counts, err = s.StatusCounts(ctx)
	if err != nil || counts.Engagements[JobSent] != 1 || counts.EngagementFeedbacks[JobPending] != 1 || engager.calls != 1 {
		t.Fatalf("recovery: counts=%#v calls=%d err=%v", counts, engager.calls, err)
	}
}

func TestResetUnsentFailedExcludesUnknownAndCompletedActions(t *testing.T) {
	for _, kind := range []string{"reply", "engagement"} {
		for _, status := range []JobStatus{JobFailed, JobUnknown, JobSent, JobPending, JobSending} {
			t.Run(kind+"/"+string(status), func(t *testing.T) {
				s := testStore(t)
				ctx := t.Context()
				var action string
				if kind == "reply" {
					prepareMappedInbound(t, s, "inbound")
					job, err := s.ClaimReply(ctx)
					if err != nil || job == nil {
						t.Fatalf("claim: %v", err)
					}
					action = job.ActionID
				} else {
					prepareMappedNotification(t, s, PlatformBilibili, "a", "notice")
					if _, err := s.AcceptEngagement(ctx, IncomingEngagement{EventID: "like", MessageID: "notice", UserID: "member", ExpectedChatID: "chat-1", ReactionType: "THUMBSUP"}); err != nil {
						t.Fatal(err)
					}
					job, err := s.ClaimEngagement(ctx)
					if err != nil || job == nil {
						t.Fatalf("claim: %v", err)
					}
					action = job.ActionID
				}
				table := kind + "_jobs"
				if _, err := s.DB().ExecContext(ctx, "UPDATE "+table+" SET status=? WHERE action_id=?", status, action); err != nil {
					t.Fatal(err)
				}
				changed, err := s.ResetUnsentFailedToPending(ctx, kind, action)
				if err != nil || changed != (status == JobFailed) {
					t.Fatalf("reset %s: %v %v", status, changed, err)
				}
				if changed, err = s.ResetUnsentFailedToPending(ctx, kind, action); err != nil || changed {
					t.Fatalf("repeated reset: %v %v", changed, err)
				}
				if _, err := s.DB().ExecContext(ctx, "UPDATE "+table+" SET status='failed',external_id='already-executed' WHERE action_id=?", action); err != nil {
					t.Fatal(err)
				}
				if changed, err = s.ResetUnsentFailedToPending(ctx, kind, action); err != nil || changed {
					t.Fatalf("reset action with platform receipt: %v %v", changed, err)
				}
				if _, err := s.ResetUnsentFailedToPending(ctx, "notification", action); err == nil {
					t.Fatal("unrelated failed job kind accepted")
				}
			})
		}
	}
}
