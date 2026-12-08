package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pgvector/pgvector-go"

	"github.com/timofey/newsroom/internal/application/ports"
	"github.com/timofey/newsroom/internal/domain/event"
)

type EventRepository struct {
	pool *pgxpool.Pool
}

func NewEventRepository(pool *pgxpool.Pool) *EventRepository {
	return &EventRepository{pool: pool}
}

func (r *EventRepository) Create(ctx context.Context, e *event.Event) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	if err := r.insertEvent(ctx, tx, e); err != nil {
		return err
	}
	if err := r.insertSources(ctx, tx, e.ID, e.Sources); err != nil {
		return err
	}
	if err := r.insertRevisions(ctx, tx, e.ID, e.History); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

func (r *EventRepository) Update(ctx context.Context, e *event.Event) error {
	meta, err := json.Marshal(e.Metadata)
	if err != nil {
		return fmt.Errorf("marshal metadata: %w", err)
	}

	var embedding any
	if len(e.Embedding) > 0 {
		embedding = pgvector.NewVector(e.Embedding)
	}

	tag, err := r.pool.Exec(ctx, `
		UPDATE events SET
			title = $2, summary = $3, embedding = $4,
			importance = $5, confidence = $6,
			editorial_state = $7, publication_status = $8,
			metadata = $9, version = $10, updated_at = $11
		WHERE id = $1 AND version = $10 - 1
	`, e.ID, e.Title, e.Summary, embedding,
		e.Importance, e.Confidence,
		string(e.EditorialState), string(e.PublicationStatus),
		meta, e.Version, e.UpdatedAt)
	if err != nil {
		return fmt.Errorf("update event: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return event.ErrVersionConflict
	}
	return nil
}

func (r *EventRepository) GetByID(ctx context.Context, id uuid.UUID) (*event.Event, error) {
	row := r.pool.QueryRow(ctx, `
		SELECT id, title, summary, importance, confidence,
		       editorial_state, publication_status, metadata,
		       version, created_at, updated_at
		FROM events WHERE id = $1
	`, id)

	e, err := scanEvent(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("event not found: %w", err)
		}
		return nil, err
	}

	sources, err := r.loadSources(ctx, id)
	if err != nil {
		return nil, err
	}
	e.Sources = sources
	return e, nil
}

func (r *EventRepository) SearchSimilar(ctx context.Context, embedding []float32, limit int, threshold float64) ([]ports.SimilarEvent, error) {
	vec := pgvector.NewVector(embedding)
	rows, err := r.pool.Query(ctx, `
		SELECT e.id, e.title, e.summary, e.importance, e.confidence,
		       e.editorial_state, e.publication_status, e.metadata,
		       e.version, e.created_at, e.updated_at,
		       1 - (e.embedding <=> $1) AS similarity
		FROM events e
		WHERE e.embedding IS NOT NULL
		  AND e.publication_status != 'published'
		  AND 1 - (e.embedding <=> $1) >= $2
		ORDER BY e.embedding <=> $1
		LIMIT $3
	`, vec, threshold, limit)
	if err != nil {
		return nil, fmt.Errorf("search similar: %w", err)
	}
	defer rows.Close()

	var results []ports.SimilarEvent
	for rows.Next() {
		var sim float64
		e, err := scanEventFromRows(rows, &sim)
		if err != nil {
			return nil, err
		}
		results = append(results, ports.SimilarEvent{Event: e, Similarity: sim})
	}
	return results, rows.Err()
}

func (r *EventRepository) ListByEditorialState(ctx context.Context, state event.EditorialState, limit int) ([]*event.Event, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, title, summary, importance, confidence,
		       editorial_state, publication_status, metadata,
		       version, created_at, updated_at
		FROM events
		WHERE editorial_state = $1
		ORDER BY importance DESC
		LIMIT $2
	`, string(state), limit)
	if err != nil {
		return nil, fmt.Errorf("list by state: %w", err)
	}
	defer rows.Close()

	var events []*event.Event
	for rows.Next() {
		e, err := scanEventFromRows(rows, nil)
		if err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, rows.Err()
}

func (r *EventRepository) insertEvent(ctx context.Context, tx pgx.Tx, e *event.Event) error {
	meta, err := json.Marshal(e.Metadata)
	if err != nil {
		return fmt.Errorf("marshal metadata: %w", err)
	}

	var embedding any
	if len(e.Embedding) > 0 {
		embedding = pgvector.NewVector(e.Embedding)
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO events (
			id, title, summary, embedding, importance, confidence,
			editorial_state, publication_status, metadata, version,
			created_at, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
	`, e.ID, e.Title, e.Summary, embedding, e.Importance, e.Confidence,
		string(e.EditorialState), string(e.PublicationStatus), meta, e.Version,
		e.CreatedAt, e.UpdatedAt)
	if err != nil {
		return fmt.Errorf("insert event: %w", err)
	}
	return nil
}

func (r *EventRepository) insertSources(ctx context.Context, tx pgx.Tx, eventID uuid.UUID, sources []event.SourceReference) error {
	for _, s := range sources {
		id := s.ID
		if id == uuid.Nil {
			id = uuid.New()
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO event_sources (
				id, event_id, source_id, telegram_message_id,
				content_hash, excerpt, reliability, fetched_at
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		`, id, eventID, s.SourceID, s.TelegramMessageID,
			s.ContentHash, s.Excerpt, s.Reliability, s.FetchedAt)
		if err != nil {
			return fmt.Errorf("insert event source: %w", err)
		}
	}
	return nil
}

func (r *EventRepository) insertRevisions(ctx context.Context, tx pgx.Tx, eventID uuid.UUID, revisions []event.Revision) error {
	for _, rev := range revisions {
		id := rev.ID
		if id == uuid.Nil {
			id = uuid.New()
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO event_revisions (id, event_id, action, actor, snapshot, created_at)
			VALUES ($1,$2,$3,$4,$5,$6)
		`, id, eventID, rev.Action, rev.Actor, rev.Snapshot, rev.CreatedAt)
		if err != nil {
			return fmt.Errorf("insert revision: %w", err)
		}
	}
	return nil
}

func (r *EventRepository) loadSources(ctx context.Context, eventID uuid.UUID) ([]event.SourceReference, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, source_id, telegram_message_id, content_hash,
		       excerpt, reliability, fetched_at
		FROM event_sources WHERE event_id = $1
		ORDER BY fetched_at ASC
	`, eventID)
	if err != nil {
		return nil, fmt.Errorf("load sources: %w", err)
	}
	defer rows.Close()

	var sources []event.SourceReference
	for rows.Next() {
		var s event.SourceReference
		if err := rows.Scan(&s.ID, &s.SourceID, &s.TelegramMessageID,
			&s.ContentHash, &s.Excerpt, &s.Reliability, &s.FetchedAt); err != nil {
			return nil, err
		}
		sources = append(sources, s)
	}
	return sources, rows.Err()
}

type eventScanner interface {
	Scan(dest ...any) error
}

func scanEvent(row pgx.Row) (*event.Event, error) {
	return scanEventFromRow(row)
}

func scanEventFromRows(rows pgx.Rows, similarity *float64) (*event.Event, error) {
	var e event.Event
	var editorialState, pubStatus string
	var meta []byte

	dest := []any{
		&e.ID, &e.Title, &e.Summary, &e.Importance, &e.Confidence,
		&editorialState, &pubStatus, &meta,
		&e.Version, &e.CreatedAt, &e.UpdatedAt,
	}
	if similarity != nil {
		dest = append(dest, similarity)
	}

	if err := rows.Scan(dest...); err != nil {
		return nil, err
	}
	e.EditorialState = event.EditorialState(editorialState)
	e.PublicationStatus = event.PublicationStatus(pubStatus)
	if len(meta) > 0 {
		_ = json.Unmarshal(meta, &e.Metadata)
	}
	if e.Metadata == nil {
		e.Metadata = event.Metadata{}
	}
	return &e, nil
}

func scanEventFromRow(row eventScanner) (*event.Event, error) {
	var e event.Event
	var editorialState, pubStatus string
	var meta []byte

	if err := row.Scan(
		&e.ID, &e.Title, &e.Summary, &e.Importance, &e.Confidence,
		&editorialState, &pubStatus, &meta,
		&e.Version, &e.CreatedAt, &e.UpdatedAt,
	); err != nil {
		return nil, err
	}
	e.EditorialState = event.EditorialState(editorialState)
	e.PublicationStatus = event.PublicationStatus(pubStatus)
	if len(meta) > 0 {
		_ = json.Unmarshal(meta, &e.Metadata)
	}
	if e.Metadata == nil {
		e.Metadata = event.Metadata{}
	}
	return &e, nil
}

// Ensure interface compliance at compile time.
var _ ports.EventRepository = (*EventRepository)(nil)

// AttachSource adds a source reference within a transaction-safe path.
func (r *EventRepository) AttachSource(ctx context.Context, e *event.Event, source event.SourceReference) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	if err := r.insertSources(ctx, tx, e.ID, []event.SourceReference{source}); err != nil {
		return err
	}

	meta, err := json.Marshal(e.Metadata)
	if err != nil {
		return err
	}

	tag, err := tx.Exec(ctx, `
		UPDATE events SET
			importance = $2, version = $3, updated_at = $4, metadata = $5
		WHERE id = $1 AND version = $3 - 1
	`, e.ID, e.Importance, e.Version, e.UpdatedAt, meta)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return event.ErrVersionConflict
	}

	latestRev := e.History[len(e.History)-1]
	if err := r.insertRevisions(ctx, tx, e.ID, []event.Revision{latestRev}); err != nil {
		return err
	}

	return tx.Commit(ctx)
}
