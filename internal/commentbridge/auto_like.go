package commentbridge

import (
	"context"
	"errors"
	"strings"
	"time"
)

const (
	AutoLikeSkipped     JobStatus = "skipped"
	AutoLikeUnavailable JobStatus = "unavailable"
	// Delivery-only states for notifications reissued after a thumbs-down.
	AutoUnlikePending JobStatus = "unlike_pending"
	AutoUnlikeSent    JobStatus = "unlike_sent"
	AutoUnlikeFailed  JobStatus = "unlike_failed"
	AutoUnlikeUnknown JobStatus = "unlike_unknown"
)

// The creator inbox normalizes a top-level comment to its own root and no
// parent. Missing authors or ambiguous thread relationships never qualify.
func autoLikeCandidate(c Comment) bool {
	return c.Platform == PlatformBilibili && c.ID != "" && c.ID != "0" && c.RootID == c.ID &&
		c.ParentID == "" && c.ResourceID != "" && c.ResourceID != "0" &&
		c.AccountID != "" && c.AuthorID != "" && c.AuthorID != "0" && c.AuthorID != c.AccountID &&
		strings.TrimSpace(c.Text) != ""
}

// ErrAutoLikeQuietHours means the request was skipped before transmission.
var ErrAutoLikeQuietHours = errors.New("outside automatic like hours")

type autoLikeEngager interface {
	CommentEngager
	AccountID() string
	AutoLikeInHours() bool
	AutoLikeReady() bool
}

// prepareAutoLike resolves an optional review before the first Feishu send.
// A crash during review skips the like. A crash during a write makes only the
// like unknown, so the still-pending notification can report that outcome.
func (b *Bridge) prepareAutoLike(ctx context.Context, job *NotificationJob) (resultErr error) {
	c := job.Comment
	engager, ok := b.Engagers[PlatformBilibili].(autoLikeEngager)
	defer func() {
		if resultErr != nil {
			// Don't strand a notification on cancellation or a transient DB error.
			fallback, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, _ = b.Store.db.ExecContext(fallback, `UPDATE auto_like_jobs
				SET status=CASE status WHEN 'sending' THEN 'unknown' ELSE 'unavailable' END
				WHERE notification_id=? AND status IN ('reviewing','sending')`, job.ActionID)
		}
	}()
	finish := func(from, to JobStatus) error {
		result, err := b.Store.db.ExecContext(ctx, "UPDATE auto_like_jobs SET status=? WHERE notification_id=? AND status=?", to, job.ActionID, from)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return errors.New("auto-like reservation lost")
		}
		return nil
	}
	if b.ReviewBilibiliLike == nil || !autoLikeCandidate(c) || !ok || engager.Platform() != c.Platform ||
		engager.AccountID() != c.AccountID || !engager.AutoLikeInHours() || !engager.AutoLikeReady() {
		return finish("reviewing", AutoLikeSkipped)
	}
	approve, err := b.ReviewBilibiliLike(ctx, c.ResourceTitle, c.Text)
	if err != nil {
		return finish("reviewing", AutoLikeUnavailable)
	}
	if !approve || !engager.AutoLikeInHours() || !engager.AutoLikeReady() || ctx.Err() != nil {
		return finish("reviewing", AutoLikeSkipped)
	}
	// Reserve the platform write atomically against any earlier manual job.
	// AcceptEngagement checks the reverse direction in its own transaction.
	var state JobStatus
	err = b.Store.db.QueryRowContext(ctx, `UPDATE auto_like_jobs SET status=CASE WHEN EXISTS(
		SELECT 1 FROM engagement_jobs WHERE platform=? AND account_id=? AND comment_id=? AND kind='like'
		) THEN 'skipped' ELSE 'sending' END
		WHERE notification_id=? AND status='reviewing' RETURNING status`, c.Platform, c.AccountID, c.ID, job.ActionID).Scan(&state)
	if err != nil || state != JobSending {
		return err
	}
	id, callErr := engager.Engage(ctx, c, EngagementAutoLike)
	if errors.Is(callErr, ErrAutoLikeQuietHours) {
		return finish(JobSending, AutoLikeSkipped)
	}
	status := JobSent
	switch {
	case IsUnknownOutcome(callErr) || (callErr == nil && id != c.ID):
		status = JobUnknown
	case callErr != nil:
		status = JobFailed
	}
	if err = finish(JobSending, status); err != nil {
		return err
	}
	if status == JobSent {
		return b.Store.RecordCredentialSuccess(ctx, c.Platform, c.AccountID)
	}
	return b.recordCredentialInvalid(ctx, c.Platform, c.AccountID, callErr)
}
