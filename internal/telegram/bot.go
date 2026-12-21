// Package telegram is a minimal Telegram Bot API client: publishing posts
// (text, photo, video, albums), deleting our own messages and long-polling
// updates for the admin bot.
package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Bot is a Bot API client.
type Bot struct {
	token string
	base  string
	http  *http.Client
}

// New creates a client. base is usually https://api.telegram.org.
func New(token, base string) *Bot {
	return &Bot{token: token, base: strings.TrimRight(base, "/"), http: &http.Client{Timeout: 120 * time.Second}}
}

// APIError is an error answer from Telegram.
type APIError struct {
	Code        int
	Description string
	RetryAfter  int
}

func (e *APIError) Error() string {
	return fmt.Sprintf("telegram %d: %s", e.Code, e.Description)
}

// IsRetryable reports whether repeating the call may succeed.
func IsRetryable(err error) bool {
	var api *APIError
	if errors.As(err, &api) {
		return api.Code == 429 || api.Code >= 500
	}
	return true // network errors
}

// IsParseError reports an HTML entity parsing error.
func IsParseError(err error) bool {
	var api *APIError
	return errors.As(err, &api) && api.Code == 400 && strings.Contains(strings.ToLower(api.Description), "parse entities")
}

// IsPermissionError reports missing admin rights or a wrong chat.
func IsPermissionError(err error) bool {
	var api *APIError
	if !errors.As(err, &api) {
		return false
	}
	d := strings.ToLower(api.Description)
	return api.Code == 403 || strings.Contains(d, "not enough rights") || strings.Contains(d, "chat not found") || strings.Contains(d, "need administrator rights")
}

type envelope struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	ErrorCode   int             `json:"error_code"`
	Description string          `json:"description"`
	Parameters  struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters"`
}

func (b *Bot) url(method string) string { return b.base + "/bot" + b.token + "/" + method }

func (b *Bot) call(ctx context.Context, method string, params any, out any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.url(method), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return b.do(req, out)
}

func (b *Bot) do(req *http.Request, out any) error {
	resp, err := b.http.Do(req)
	if err != nil {
		// Never leak the token in logs: url.Error contains the URL.
		return errors.New(strings.ReplaceAll(err.Error(), b.token, "***"))
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("telegram: bad response (status %d)", resp.StatusCode)
	}
	if !env.OK {
		return &APIError{Code: env.ErrorCode, Description: env.Description, RetryAfter: env.Parameters.RetryAfter}
	}
	if out != nil {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}

// Message is the part of a sent message we need.
type Message struct {
	MessageID int64 `json:"message_id"`
}

// InlineButton is an inline keyboard button.
type InlineButton struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data,omitempty"`
	URL          string `json:"url,omitempty"`
}

// Keyboard is reply_markup with inline buttons.
type Keyboard struct {
	InlineKeyboard [][]InlineButton `json:"inline_keyboard"`
}

// SendOpts carries optional arguments for a send. ReplyTo is the message id
// of an earlier post in the same chat. allow_sending_without_reply is always
// set, so a missing original becomes an ordinary post.
type SendOpts struct {
	Keyboard *Keyboard
	ReplyTo  int64
}

func replyParameters(messageID int64) map[string]any {
	if messageID == 0 {
		return nil
	}
	return map[string]any{
		"message_id":                  messageID,
		"allow_sending_without_reply": true,
	}
}

func firstOpts(opts []SendOpts) SendOpts {
	if len(opts) == 0 {
		return SendOpts{}
	}
	return opts[0]
}

// SendText sends an HTML message.
func (b *Bot) SendText(ctx context.Context, chat, html string, kb *Keyboard, opts ...SendOpts) (Message, error) {
	params := map[string]any{
		"chat_id":              chat,
		"text":                 html,
		"parse_mode":           "HTML",
		"link_preview_options": map[string]bool{"is_disabled": true},
	}
	if html == "" {
		return Message{}, errors.New("empty text")
	}
	if kb != nil {
		params["reply_markup"] = kb
	}
	if rp := replyParameters(firstOpts(opts).ReplyTo); rp != nil {
		params["reply_parameters"] = rp
	}
	var m Message
	err := b.call(ctx, "sendMessage", params, &m)
	return m, err
}

// SendPlain sends text without parse mode (fallback after a parse error).
func (b *Bot) SendPlain(ctx context.Context, chat, text string) (Message, error) {
	var m Message
	err := b.call(ctx, "sendMessage", map[string]any{"chat_id": chat, "text": text}, &m)
	return m, err
}

// Media is a local file to upload.
type Media struct {
	Kind string // photo | video | animation
	Path string
}

// SendMedia sends one media file with an HTML caption.
func (b *Bot) SendMedia(ctx context.Context, chat string, m Media, caption string, opts ...SendOpts) (Message, error) {
	method, field := mediaMethod(m.Kind)
	if method == "" {
		return Message{}, fmt.Errorf("unsupported media kind %q", m.Kind)
	}
	fields := map[string]string{"chat_id": chat, "caption": caption, "parse_mode": "HTML"}
	if kb := firstOpts(opts).Keyboard; kb != nil {
		raw, _ := json.Marshal(kb)
		fields["reply_markup"] = string(raw)
	}
	if m.Kind == "video" {
		fields["supports_streaming"] = "true"
	}
	if rp := replyParameters(firstOpts(opts).ReplyTo); rp != nil {
		raw, _ := json.Marshal(rp)
		fields["reply_parameters"] = string(raw)
	}
	var msg Message
	err := b.upload(ctx, method, fields, map[string]string{field: m.Path}, &msg)
	return msg, err
}

// SendAlbum sends 2..10 media files; the caption goes to the first item.
func (b *Bot) SendAlbum(ctx context.Context, chat string, items []Media, caption string, opts ...SendOpts) ([]Message, error) {
	if len(items) < 2 || len(items) > 10 {
		return nil, fmt.Errorf("album needs 2..10 items, got %d", len(items))
	}
	var group []map[string]string
	files := map[string]string{}
	for i, it := range items {
		if it.Kind != "photo" && it.Kind != "video" {
			return nil, fmt.Errorf("album supports photo and video, got %q", it.Kind)
		}
		name := "file" + strconv.Itoa(i)
		files[name] = it.Path
		entry := map[string]string{"type": it.Kind, "media": "attach://" + name}
		if i == 0 && caption != "" {
			entry["caption"] = caption
			entry["parse_mode"] = "HTML"
		}
		group = append(group, entry)
	}
	raw, _ := json.Marshal(group)
	fields := map[string]string{"chat_id": chat, "media": string(raw)}
	if rp := replyParameters(firstOpts(opts).ReplyTo); rp != nil {
		replyRaw, _ := json.Marshal(rp)
		fields["reply_parameters"] = string(replyRaw)
	}
	var msgs []Message
	err := b.upload(ctx, "sendMediaGroup", fields, files, &msgs)
	return msgs, err
}

func mediaMethod(kind string) (string, string) {
	switch kind {
	case "photo":
		return "sendPhoto", "photo"
	case "video":
		return "sendVideo", "video"
	case "animation":
		return "sendAnimation", "animation"
	}
	return "", ""
}

func (b *Bot) upload(ctx context.Context, method string, fields, files map[string]string, out any) error {
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		err := func() error {
			for k, v := range fields {
				if err := mw.WriteField(k, v); err != nil {
					return err
				}
			}
			for field, path := range files {
				f, err := os.Open(path)
				if err != nil {
					return err
				}
				part, err := mw.CreateFormFile(field, filepath.Base(path))
				if err == nil {
					_, err = io.Copy(part, f)
				}
				_ = f.Close()
				if err != nil {
					return err
				}
			}
			return mw.Close()
		}()
		_ = pw.CloseWithError(err)
	}()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.url(method), pr)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return b.do(req, out)
}

// DeleteMessage deletes a message. Callers must only pass ids of messages the
// newsroom published itself (see publisher.DeletePost).
func (b *Bot) DeleteMessage(ctx context.Context, chat string, messageID int64) error {
	return b.call(ctx, "deleteMessage", map[string]any{"chat_id": chat, "message_id": messageID}, nil)
}

// Update is a subset of the Bot API update.
type Update struct {
	UpdateID int64 `json:"update_id"`
	Message  *struct {
		ReplyTo   *Message `json:"reply_to_message"`
		MessageID int64    `json:"message_id"`
		Text      string   `json:"text"`
		From      *User    `json:"from"`
		Chat      struct {
			ID int64 `json:"id"`
		} `json:"chat"`
	} `json:"message"`
	CallbackQuery *struct {
		ID      string `json:"id"`
		From    User   `json:"from"`
		Data    string `json:"data"`
		Message *struct {
			MessageID int64 `json:"message_id"`
			Chat      struct {
				ID int64 `json:"id"`
			} `json:"chat"`
		} `json:"message"`
	} `json:"callback_query"`
}

// User is a Telegram user.
type User struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

// GetUpdates long-polls for updates.
func (b *Bot) GetUpdates(ctx context.Context, offset int64, timeout int) ([]Update, error) {
	var ups []Update
	err := b.call(ctx, "getUpdates", map[string]any{
		"offset": offset, "timeout": timeout,
		"allowed_updates": []string{"message", "callback_query"},
	}, &ups)
	return ups, err
}

// AnswerCallback acknowledges a button press.
func (b *Bot) AnswerCallback(ctx context.Context, id, text string) error {
	return b.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": id, "text": text}, nil)
}

// EditText replaces text and removes the keyboard of a bot message.
func (b *Bot) EditText(ctx context.Context, chatID, messageID int64, html string) error {
	return b.call(ctx, "editMessageText", map[string]any{
		"chat_id": chatID, "message_id": messageID, "text": html, "parse_mode": "HTML",
		"link_preview_options": map[string]bool{"is_disabled": true},
	}, nil)
}

// GetMe checks the token.
func (b *Bot) GetMe(ctx context.Context) (User, error) {
	var u User
	err := b.call(ctx, "getMe", map[string]any{}, &u)
	return u, err
}

// ChatMember is the bot's membership in a chat.
type ChatMember struct {
	Status          string `json:"status"`
	CanPostMessages bool   `json:"can_post_messages"`
	CanDelete       bool   `json:"can_delete_messages"`
}

// GetChatMember returns membership info (used to verify admin rights).
func (b *Bot) GetChatMember(ctx context.Context, chat string, userID int64) (ChatMember, error) {
	var m ChatMember
	err := b.call(ctx, "getChatMember", map[string]any{"chat_id": chat, "user_id": userID}, &m)
	return m, err
}
