// Package moderation implements deletion requests and the admin bot.
//
// Published posts are never deleted automatically. The operator agent (or the
// API) files a deletion request with a reason; the owner gets the post link,
// the reason and two buttons in Telegram; only an approval from a user listed
// in ADMIN_TELEGRAM_USER_IDS deletes the messages. Only message ids recorded
// in the posts table can be deleted, so InsideAds posts are never touched.
package moderation

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/timofey/newsroom/internal/config"
	"github.com/timofey/newsroom/internal/editorial"
	"github.com/timofey/newsroom/internal/policy"
	"github.com/timofey/newsroom/internal/telegram"
)

// Errors.
var (
	ErrNotPublished = errors.New("post is not published")
	ErrNotAdmin     = errors.New("user is not an admin")
	ErrNotPending   = errors.New("request is not pending")
)

// Service handles deletion requests.
type Service struct {
	Pool     *pgxpool.Pool
	Bot      *telegram.Bot // nil when no bot token
	Cfg      *config.Config
	Profiles []editorial.Profile
	Log      *slog.Logger
}

// Request is a deletion request with its post link(s).
type Request struct {
	ID        int64    `json:"id"`
	PostID    int64    `json:"post_id"`
	ChannelID string   `json:"channel_id"`
	Links     []string `json:"links"`
	Reason    string   `json:"reason"`
	Status    string   `json:"status"`
	Delivered bool     `json:"delivered"`
}

func (s *Service) profile(id string) (editorial.Profile, bool) {
	for _, p := range s.Profiles {
		if p.ID == id {
			return p, true
		}
	}
	return editorial.Profile{}, false
}

// RequestDeletion records a request and sends it to the owner for approval.
func (s *Service) RequestDeletion(ctx context.Context, postID int64, reason, requestedBy string) (Request, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return Request{}, errors.New("reason is required")
	}
	var status, channelID string
	var ids []int64
	err := s.Pool.QueryRow(ctx, `SELECT status, channel_id, telegram_message_ids FROM posts WHERE id=$1`, postID).Scan(&status, &channelID, &ids)
	if errors.Is(err, pgx.ErrNoRows) {
		return Request{}, fmt.Errorf("post %d not found", postID)
	}
	if err != nil {
		return Request{}, err
	}
	if status != "published" || len(ids) == 0 {
		return Request{}, ErrNotPublished
	}
	prof, _ := s.profile(channelID)
	req := Request{PostID: postID, ChannelID: channelID, Reason: reason, Status: "pending"}
	for _, id := range ids {
		req.Links = append(req.Links, prof.PostLink(id))
	}
	if err := s.Pool.QueryRow(ctx, `INSERT INTO deletion_requests (post_id, reason, requested_by) VALUES ($1,$2,$3) RETURNING id`, postID, reason, requestedBy).Scan(&req.ID); err != nil {
		return Request{}, err
	}
	if s.Bot != nil && s.Cfg.AlertChatID != 0 {
		text := fmt.Sprintf("🗑 <b>Запрос на удаление поста</b>\n%s\n\nПричина: %s\n\nУдалять?", strings.Join(req.Links, "\n"), policy.EscapeHTML(reason))
		kb := &telegram.Keyboard{InlineKeyboard: [][]telegram.InlineButton{{
			{Text: "Удалить", CallbackData: fmt.Sprintf("del:yes:%d", req.ID)},
			{Text: "Оставить", CallbackData: fmt.Sprintf("del:no:%d", req.ID)},
		}}}
		if _, err := s.Bot.SendText(ctx, strconv.FormatInt(s.Cfg.AlertChatID, 10), text, kb); err != nil {
			s.Log.Error("send deletion request", "err", err)
		} else {
			req.Delivered = true
		}
	}
	return req, nil
}

// Decide applies the owner's answer. Deletion happens only on approval.
func (s *Service) Decide(ctx context.Context, requestID int64, approve bool, userID int64) (string, error) {
	if !s.Cfg.IsAdmin(userID) {
		return "", ErrNotAdmin
	}
	var postID int64
	var status string
	if err := s.Pool.QueryRow(ctx, `SELECT post_id, status FROM deletion_requests WHERE id=$1`, requestID).Scan(&postID, &status); err != nil {
		return "", err
	}
	if status != "pending" {
		return "", ErrNotPending
	}
	who := strconv.FormatInt(userID, 10)
	if !approve {
		_, err := s.Pool.Exec(ctx, `UPDATE deletion_requests SET status='rejected', decided_at=now(), decided_by=$2 WHERE id=$1`, requestID, who)
		return "Пост оставлен", err
	}
	if err := s.DeletePost(ctx, postID); err != nil {
		_, _ = s.Pool.Exec(ctx, `UPDATE deletion_requests SET status='failed', decided_at=now(), decided_by=$2, error=$3 WHERE id=$1`, requestID, who, err.Error())
		return "", err
	}
	_, err := s.Pool.Exec(ctx, `UPDATE deletion_requests SET status='done', decided_at=now(), decided_by=$2 WHERE id=$1`, requestID, who)
	return "Пост удалён", err
}

// DeletePost deletes the Telegram messages of one of our posts. It refuses
// anything that is not a published post of the newsroom.
func (s *Service) DeletePost(ctx context.Context, postID int64) error {
	if s.Bot == nil {
		return errors.New("telegram bot is not configured")
	}
	var status, channelID string
	var ids []int64
	if err := s.Pool.QueryRow(ctx, `SELECT status, channel_id, telegram_message_ids FROM posts WHERE id=$1`, postID).Scan(&status, &channelID, &ids); err != nil {
		return err
	}
	if status != "published" || len(ids) == 0 {
		return ErrNotPublished
	}
	prof, ok := s.profile(channelID)
	if !ok {
		return fmt.Errorf("unknown channel %s", channelID)
	}
	for _, id := range ids {
		if err := s.Bot.DeleteMessage(ctx, prof.Chat, id); err != nil {
			return fmt.Errorf("delete message %d: %w", id, err)
		}
	}
	_, err := s.Pool.Exec(ctx, `UPDATE posts SET status='deleted', updated_at=now() WHERE id=$1`, postID)
	return err
}
