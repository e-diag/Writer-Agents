package threads

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// token returns the access token to send. A row in threads_tokens wins over
// the environment. The value is never logged.
func (s *Service) token(ctx context.Context) (string, error) {
	tok, updated, expires, err := s.readToken(ctx)
	if err != nil {
		return "", err
	}
	if tok == "" {
		if s.EnvToken == "" {
			return "", errors.New("threads token is not configured")
		}
		if err := s.writeToken(ctx, s.EnvToken, s.now(), time.Time{}); err != nil {
			s.log().Error("store threads token", "err", Redact(err.Error(), s.EnvToken))
		}
		return s.EnvToken, nil
	}
	if !needsRefresh(s.now(), updated, expires) || s.Client == nil {
		return tok, nil
	}
	fresh, expiresIn, err := s.Client.Refresh(ctx, tok)
	if err != nil {
		s.alert(ctx, "threads-token-refresh", "Не обновился токен Threads. Публикация продолжается с прежним токеном, пока он действует. "+truncateAlert(Redact(err.Error(), tok)))
		return tok, nil
	}
	exp := time.Time{}
	if expiresIn > 0 {
		exp = s.now().Add(time.Duration(expiresIn) * time.Second)
	}
	if err := s.writeToken(ctx, fresh, s.now(), exp); err != nil {
		s.alert(ctx, "threads-token-refresh", "Threads выдал новый токен, но записать его не удалось. "+truncateAlert(Redact(err.Error(), fresh)))
		return fresh, nil
	}
	s.log().Info("threads token refreshed")
	return fresh, nil
}

func needsRefresh(now, updated, expires time.Time) bool {
	if updated.IsZero() || now.Sub(updated) < 24*time.Hour {
		return false
	}
	if now.Sub(updated) >= tokenRefreshEvery {
		return true
	}
	return !expires.IsZero() && !expires.After(now.Add(tokenRefreshEvery))
}

func (s *Service) readToken(ctx context.Context) (token string, updated, expires time.Time, err error) {
	var exp *time.Time
	err = s.Pool.QueryRow(ctx, `SELECT access_token, refreshed_at, expires_at FROM threads_tokens WHERE id=1`).Scan(&token, &updated, &exp)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", time.Time{}, time.Time{}, nil
	}
	if err != nil {
		return "", time.Time{}, time.Time{}, err
	}
	if exp != nil {
		expires = *exp
	}
	return token, updated, expires, nil
}

func (s *Service) writeToken(ctx context.Context, token string, updated, expires time.Time) error {
	var exp any
	if !expires.IsZero() {
		exp = expires
	}
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO threads_tokens (id, access_token, refreshed_at, expires_at)
		VALUES (1, $1, $2, $3)
		ON CONFLICT (id) DO UPDATE SET access_token=EXCLUDED.access_token, refreshed_at=EXCLUDED.refreshed_at, expires_at=EXCLUDED.expires_at`,
		token, updated, exp)
	return err
}
