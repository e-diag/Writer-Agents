package strayclash

import (
	"context"
	"errors"
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/timofey/newsroom/internal/telegram"
)

func keyboard(id int64) *telegram.Keyboard {
	var row []telegram.InlineButton
	for _, label := range []string{"Approve", "Edit", "Reject"} {
		row = append(row, telegram.InlineButton{Text: label, CallbackData: fmt.Sprintf("stray:%s:%d", strings.ToLower(label), id)})
	}
	return &telegram.Keyboard{InlineKeyboard: [][]telegram.InlineButton{row}}
}

func (s *Service) deliver(ctx context.Context) error {
	for {
		err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			var id int64
			var platform, persona, rubric, text, path string
			var at time.Time
			err := tx.QueryRow(ctx, `SELECT id,platform,persona,rubric,text,media_path,scheduled_at FROM stray_posts
 WHERE status='pending_approval' AND telegram_message_id=0 ORDER BY scheduled_at LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&id, &platform, &persona, &rubric, &text, &path, &at)
			if err != nil {
				return err
			}
			caption := html.EscapeString(fmt.Sprintf("#%d %s %s\n%s · %s\n\n%s", id, platform, at.In(s.loc).Format("02 Jan 15:04 MST"), persona, rubric, text))
			chat := strconv.FormatInt(s.cfg.AlertChatID, 10)
			var msg telegram.Message
			if path != "" {
				msg, err = s.bot.SendMedia(ctx, chat, telegram.Media{Kind: "photo", Path: path}, caption, telegram.SendOpts{Keyboard: keyboard(id)})
			} else {
				msg, err = s.bot.SendText(ctx, chat, caption, keyboard(id))
			}
			if err != nil || msg.MessageID == 0 {
				return errors.New("failed to deliver Telegram draft")
			}
			_, err = tx.Exec(ctx, `UPDATE stray_posts SET telegram_chat_id=$2,telegram_message_id=$3,updated_at=now() WHERE id=$1`, id, s.cfg.AlertChatID, msg.MessageID)
			return err
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (s *Service) Callback(ctx context.Context, user, chat, msg int64, data string) string {
	parts := strings.Split(data, ":")
	if !s.cfg.IsAdmin(user) || chat != s.cfg.AlertChatID || msg <= 0 || len(parts) != 3 || parts[0] != "stray" {
		return "Нет доступа"
	}
	id, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || id <= 0 {
		return "Неверный номер"
	}
	var status string
	switch parts[1] {
	case "approve":
		status = "approved"
	case "reject":
		status = "rejected"
	case "edit":
		return "Ответьте на сообщение с черновиком новым текстом"
	default:
		return "Неизвестная команда"
	}
	tag, err := s.pool.Exec(ctx, `UPDATE stray_posts SET status=$4,approved_at=CASE WHEN $4='approved' THEN now() END,updated_at=now()
 WHERE id=$1 AND telegram_chat_id=$2 AND telegram_message_id=$3 AND status='pending_approval'`, id, chat, msg, status)
	if err != nil {
		return "Ошибка сохранения"
	}
	if tag.RowsAffected() == 0 {
		return "Черновик устарел"
	}
	return status
}

// Replies are bound to the exact draft message, including after a restart.
func (s *Service) Reply(ctx context.Context, user, chat, msg int64, text string) string {
	if !s.cfg.IsAdmin(user) || chat != s.cfg.AlertChatID || msg <= 0 {
		return ""
	}
	var platform, rubric string
	var id int64
	err := s.pool.QueryRow(ctx, `SELECT id,platform,rubric FROM stray_posts WHERE telegram_chat_id=$1 AND telegram_message_id=$2 AND status='pending_approval'`, chat, msg).Scan(&id, &platform, &rubric)
	if err != nil {
		return ""
	}
	text = strings.TrimSpace(text)
	if validate(text, platform, rubric) != nil {
		return "Проверьте длину, стиль и правила рубрики"
	}
	tag, err := s.pool.Exec(ctx, `UPDATE stray_posts SET text=$3,telegram_message_id=0,updated_at=now() WHERE id=$1 AND telegram_message_id=$2 AND status='pending_approval'`, id, msg, text)
	if err != nil || tag.RowsAffected() == 0 {
		return "Ошибка изменения"
	}
	if s.deliver(ctx) != nil {
		return "Сохранено, отправка повторится"
	}
	return "Черновик обновлён"
}

func (s *Service) Status(ctx context.Context) string {
	var pending, approved, published, failed int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FILTER(WHERE status='pending_approval'),count(*) FILTER(WHERE status='approved'),count(*) FILTER(WHERE status='published'),count(*) FILTER(WHERE status='failed') FROM stray_posts`).Scan(&pending, &approved, &published, &failed)
	if err != nil {
		return "Ошибка получения статуса"
	}
	return fmt.Sprintf("Stray Clash\nНа проверке %d\nОдобрено %d\nОпубликовано %d\nОшибок %d", pending, approved, published, failed)
}
