package commentbridge

import (
	"context"
	"errors"
	"testing"
)

type blockedStartupSource struct {
	entered chan struct{}
	release chan struct{}
}

func (*blockedStartupSource) Platform() Platform { return PlatformBilibili }
func (*blockedStartupSource) AccountID() string  { return "a" }
func (s *blockedStartupSource) ListRecent(ctx context.Context) ([]Comment, error) {
	close(s.entered)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.release:
		return []Comment{testComment()}, nil
	}
}

func TestMappedApprovalsCanPersistDuringSlowInitialRead(t *testing.T) {
	store := testStore(t)
	ctx := t.Context()
	prepareMappedNotification(t, store, PlatformBilibili, "a", "notice")
	source := &blockedStartupSource{entered: make(chan struct{}), release: make(chan struct{})}
	bridge := Bridge{Store: store, Sources: []CommentSource{source}}
	done := make(chan error, 1)
	go func() { done <- bridge.PollOnce(ctx) }()
	<-source.entered
	defer func() {
		close(source.release)
		if err := <-done; err != nil {
			t.Errorf("initial read after releasing approvals: %v", err)
		}
	}()
	if added, err := bridge.AcceptReply(ctx, IncomingReply{MessageID: "during-startup", ParentMessageID: "notice", ChatID: "chat-1", Text: "approved"}); err != nil || !added {
		t.Fatalf("mapped reply while poll is blocked: %v %v", added, err)
	}
	if added, err := store.AcceptEngagement(ctx, IncomingEngagement{EventID: "during-startup-like", MessageID: "notice", UserID: "member", ExpectedChatID: "chat-1", ReactionType: "THUMBSUP"}); err != nil || !added {
		t.Fatalf("mapped like while poll is blocked: %v %v", added, err)
	}
	if added, err := bridge.AcceptReply(ctx, IncomingReply{MessageID: "unmapped", ParentMessageID: "user-supplied-comment-id", ChatID: "chat-1", Text: "rejected"}); added || !errors.Is(err, ErrUnmappedReply) {
		t.Fatalf("unmapped startup reply bypassed authorization: %v %v", added, err)
	}
	counts, err := store.StatusCounts(ctx)
	if err != nil || counts.Replies[JobPending] != 1 || counts.Engagements[JobPending] != 1 {
		t.Fatalf("approvals were not durable during blocked startup: %#v %v", counts, err)
	}
}
