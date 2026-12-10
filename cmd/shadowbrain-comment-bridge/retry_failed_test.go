package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"comment-bridge/internal/commentbridge"
	"comment-bridge/internal/runlock"
)

func TestRetryFailedRequiresConfirmationAndExclusiveRunlock(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "bridge.db")
	var out bytes.Buffer
	if err := runRetryFailed(ctx, []string{"--db", path, "--action", "missing"}, &out); err == nil {
		t.Fatal("missing confirmation accepted")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("invalid recovery initialized a database")
	}
	s, err := commentbridge.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	c := commentbridge.Comment{Platform: commentbridge.PlatformBilibili, AccountID: "a", ID: "old", RootID: "old", ResourceID: "video", Text: "comment"}
	if err := s.RecordPoll(ctx, c.Platform, c.AccountID, []commentbridge.Comment{c}); err != nil {
		t.Fatal(err)
	}
	c.ID = "new"
	if err := s.RecordPoll(ctx, c.Platform, c.AccountID, []commentbridge.Comment{c}); err != nil {
		t.Fatal(err)
	}
	n, err := s.ClaimNotification(ctx)
	if err != nil || n == nil {
		t.Fatalf("notification: %v", err)
	}
	if err := s.MarkNotificationSent(ctx, n.ActionID, "notice", "chat"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AcceptReply(ctx, commentbridge.IncomingReply{MessageID: "inbound", ParentMessageID: "notice", ChatID: "chat", Text: "private reply"}); err != nil {
		t.Fatal(err)
	}
	job, err := s.ClaimReply(ctx)
	if err != nil || job == nil {
		t.Fatalf("reply: %v", err)
	}
	if err := s.MarkReplyFailed(ctx, job.ActionID, commentbridge.JobFailed, errors.New("blocked before request")); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	args := []string{"--db", path, "--action", job.ActionID, "--confirm-not-executed"}
	lock, err := runlock.Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := runRetryFailed(ctx, args, &out); err == nil {
		t.Fatal("recovery bypassed active service runlock")
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if err := runRetryFailed(ctx, args, &out); err != nil {
		t.Fatal(err)
	}
	if err := runRetryFailed(ctx, args, &out); err == nil {
		t.Fatal("the same failed action was reset twice")
	}
	readonly, err := commentbridge.OpenReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer readonly.Close()
	counts, err := readonly.StatusCounts(ctx)
	if err != nil || counts.Replies[commentbridge.JobPending] != 1 || counts.Replies[commentbridge.JobFailed] != 0 {
		t.Fatalf("recovered state: %#v %v", counts, err)
	}
	if bytes.Contains(out.Bytes(), []byte("private reply")) {
		t.Fatal("operator output leaked reply text")
	}
}
