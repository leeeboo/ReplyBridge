package commentbridge

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// ViewerHistory is derived locally, scoped to one creator and Bilibili UID.
// Counts exclude the current comment. Excerpts share the same earlier thread.
type ViewerHistory struct {
	Comments, Videos, Replies   int
	PreviousAt                  time.Time
	PreviousText, PreviousReply string
}

type Priority struct {
	Label, Reason string
}

var viewerJapanTime = time.FixedZone("Asia/Tokyo", 9*60*60)

func audienceCandidate(c Comment) bool {
	return c.Platform == PlatformBilibili && c.AccountID != "" && c.ID != "" && c.ID != "0" &&
		c.ResourceID != "" && c.ResourceID != "0" && strings.TrimSpace(c.AuthorID) != "" &&
		c.AuthorID != "0" && c.AuthorID != c.AccountID && strings.TrimSpace(c.Text) != ""
}

// ViewerBefore uses the comment's own timestamp, including for historical previews.
// An exchange on the same video on the same day alone doesn't establish a return.
func (s *Store) ViewerBefore(ctx context.Context, c Comment) (ViewerHistory, error) {
	var h ViewerHistory
	if !audienceCandidate(c) || c.PublishedAt.Unix() <= 0 {
		return h, nil
	}
	local := c.PublishedAt.In(viewerJapanTime)
	midnight := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, viewerJapanTime).UnixNano()
	var at int64
	// Reply jobs have no sent timestamp. Use the inbound command time for
	// the cutoff, require confirmed success, and prefer a paired exchange.
	err := s.db.QueryRowContext(ctx, `WITH prior AS (
		SELECT platform,account_id,comment_id,resource_id,published_at,text FROM comments
		WHERE platform=? AND account_id=? AND author_id=? AND comment_id<>?
		  AND published_at>0 AND published_at<? AND trim(text)<>'' AND resource_id NOT IN ('','0')
	), replies AS (
		SELECT r.comment_id,r.text,i.received_at FROM prior p
		JOIN reply_jobs r USING(platform,account_id,comment_id)
		JOIN inbox i ON i.message_id=r.inbound_message_id
		WHERE r.status='sent' AND i.received_at>=p.published_at AND i.received_at<?
	)
	SELECT (SELECT count(*) FROM prior),(SELECT count(DISTINCT resource_id) FROM prior),
	       (SELECT count(*) FROM replies),p.published_at,substr(p.text,1,121),
	       COALESCE((SELECT substr(r.text,1,121) FROM replies r WHERE r.comment_id=p.comment_id
	                 ORDER BY r.received_at DESC LIMIT 1),'')
	FROM prior p WHERE p.published_at<? OR p.resource_id<>?
	ORDER BY EXISTS(SELECT 1 FROM replies r WHERE r.comment_id=p.comment_id) DESC,
	         p.published_at DESC,p.comment_id DESC LIMIT 1`,
		c.Platform, c.AccountID, c.AuthorID, c.ID, c.PublishedAt.UnixNano(), c.PublishedAt.UnixNano(), midnight, c.ResourceID).
		Scan(&h.Comments, &h.Videos, &h.Replies, &at, &h.PreviousText, &h.PreviousReply)
	if errors.Is(err, sql.ErrNoRows) {
		return ViewerHistory{}, nil
	}
	if err != nil {
		return ViewerHistory{}, err
	}
	h.PreviousAt = time.Unix(0, at).In(viewerJapanTime)
	return h, nil
}
