// Package ingest accepts source posts from collectors (Telegram user account,
// X) and keeps the list of sources in sync with the "News" folder.
package ingest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/timofey/newsroom/internal/pipeline"
	"github.com/timofey/newsroom/internal/policy"
	"github.com/timofey/newsroom/internal/queue"
)

// SourceRef identifies a source. For Telegram, ExternalID is the marked peer
// id (-100...) produced by telethon.utils.get_peer_id.
type SourceRef struct {
	Kind       string `json:"kind"`
	ExternalID string `json:"external_id"`
	Username   string `json:"username"`
	Title      string `json:"title"`
}

// Signal is one source post.
type Signal struct {
	Source    SourceRef            `json:"source"`
	MessageID string               `json:"message_id"`
	Text      string               `json:"text"`
	URL       string               `json:"url"`
	PostedAt  time.Time            `json:"posted_at"`
	Media     []pipeline.MediaItem `json:"media"`
	Meta      pipeline.SignalMeta  `json:"meta"`
}

// ErrInvalid marks a malformed request from a collector.
var ErrInvalid = errors.New("invalid input")

// Service writes signals and sources.
type Service struct {
	Pool     *pgxpool.Pool
	MediaDir string
	// OwnChats are usernames of target channels; they are never sources.
	OwnChats []string
}

// Result of an ingest call.
type Result struct {
	Accepted bool   `json:"accepted"`
	SignalID int64  `json:"signal_id,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// Ingest stores a signal from an active source and enqueues processing in
// the same transaction. Repeated delivery of the same message is a no-op.
func (s *Service) Ingest(ctx context.Context, sig Signal) (Result, error) {
	if sig.Source.Kind == "" || sig.Source.ExternalID == "" || sig.MessageID == "" {
		return Result{}, fmt.Errorf("%w: source.kind, source.external_id and message_id are required", ErrInvalid)
	}
	if sig.PostedAt.IsZero() {
		sig.PostedAt = time.Now()
	}
	media := sig.Media[:0:0]
	for _, m := range sig.Media {
		if pipeline.IsInside(s.MediaDir, m.Path) {
			media = append(media, m)
		}
	}
	mediaJSON, _ := json.Marshal(media)
	metaJSON, _ := json.Marshal(sig.Meta)
	sum := sha256.Sum256([]byte(policy.Fingerprint(sig.Text)))
	hash := hex.EncodeToString(sum[:])

	var res Result
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var sourceID int64
		var active bool
		err := tx.QueryRow(ctx, `SELECT id, active FROM sources WHERE kind=$1 AND external_id=$2`, sig.Source.Kind, sig.Source.ExternalID).Scan(&sourceID, &active)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !active) {
			res = Result{Reason: "source is not in the active list"}
			return nil
		}
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `
			INSERT INTO signals (source_id, external_message_id, text, url, media, meta, content_hash, posted_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
			ON CONFLICT (source_id, external_message_id) DO NOTHING
			RETURNING id`, sourceID, sig.MessageID, sig.Text, sig.URL, mediaJSON, metaJSON, hash, sig.PostedAt).Scan(&res.SignalID)
		if errors.Is(err, pgx.ErrNoRows) {
			res = Result{Reason: "duplicate delivery"}
			return nil
		}
		if err != nil {
			return err
		}
		res.Accepted = true
		if _, err := tx.Exec(ctx, `UPDATE sources SET last_message_at=$2 WHERE id=$1`, sourceID, sig.PostedAt); err != nil {
			return err
		}
		_, err = queue.Enqueue(ctx, tx, pipeline.KindProcessSignal, map[string]int64{"signal_id": res.SignalID},
			queue.Options{DedupKey: fmt.Sprintf("signal:%d", res.SignalID)})
		return err
	})
	return res, err
}

// SyncResult reports changes of a folder sync.
type SyncResult struct {
	Active      int `json:"active"`
	Added       int `json:"added"`
	Deactivated int `json:"deactivated"`
	Skipped     int `json:"skipped"`
}

// Sync makes the active sources of (kind, origin) exactly equal to list.
// Sources removed from the folder are deactivated (kept for history).
func (s *Service) Sync(ctx context.Context, kind, origin string, list []SourceRef) (SyncResult, error) {
	var res SyncResult
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		keep := make([]string, 0, len(list))
		for _, src := range list {
			if src.ExternalID == "" || s.isOwn(src.Username) {
				res.Skipped++
				continue
			}
			var inserted bool
			err := tx.QueryRow(ctx, `
				INSERT INTO sources (kind, external_id, username, title, origin, active)
				VALUES ($1,$2,$3,$4,$5,true)
				ON CONFLICT (kind, external_id) DO UPDATE
				  SET username=$3, title=$4, origin=$5, active=true, deactivated_at=NULL, last_synced_at=now()
				RETURNING (xmax = 0)`, kind, src.ExternalID, src.Username, src.Title, origin).Scan(&inserted)
			if err != nil {
				return err
			}
			if inserted {
				res.Added++
			}
			keep = append(keep, src.ExternalID)
		}
		tag, err := tx.Exec(ctx, `UPDATE sources SET active=false, deactivated_at=now() WHERE kind=$1 AND origin=$2 AND active AND NOT (external_id = ANY($3))`, kind, origin, keep)
		if err != nil {
			return err
		}
		res.Deactivated = int(tag.RowsAffected())
		res.Active = len(keep)
		return nil
	})
	return res, err
}

func (s *Service) isOwn(username string) bool {
	u := strings.TrimPrefix(strings.ToLower(username), "@")
	if u == "" {
		return false
	}
	for _, own := range s.OwnChats {
		if strings.EqualFold(strings.TrimPrefix(own, "@"), u) {
			return true
		}
	}
	return false
}

// Heartbeat is the collector status report.
type Heartbeat struct {
	Collector     string    `json:"collector"`
	Status        string    `json:"status"` // ok | auth_required | folder_missing | error
	FolderFound   bool      `json:"folder_found"`
	Sources       int       `json:"sources"`
	LastMessageAt time.Time `json:"last_message_at"`
	Error         string    `json:"error,omitempty"`
	Version       string    `json:"version,omitempty"`
}

// SaveHeartbeat stores the collector status in kv.
func (s *Service) SaveHeartbeat(ctx context.Context, hb Heartbeat) error {
	if hb.Collector == "" {
		hb.Collector = "telegram"
	}
	raw, _ := json.Marshal(hb)
	_, err := s.Pool.Exec(ctx, `INSERT INTO kv (key, value) VALUES ($1,$2) ON CONFLICT (key) DO UPDATE SET value=$2, updated_at=now()`, "heartbeat:"+hb.Collector, raw)
	return err
}
