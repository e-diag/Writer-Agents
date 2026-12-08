package ports

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/timofey/newsroom/internal/domain/admin"
	"github.com/timofey/newsroom/internal/domain/analytics"
	"github.com/timofey/newsroom/internal/domain/channel"
	"github.com/timofey/newsroom/internal/domain/draft"
	"github.com/timofey/newsroom/internal/domain/event"
	"github.com/timofey/newsroom/internal/domain/publication"
	"github.com/timofey/newsroom/internal/domain/source"
)

type EventRepository interface {
	Create(ctx context.Context, e *event.Event) error
	Update(ctx context.Context, e *event.Event) error
	GetByID(ctx context.Context, id uuid.UUID) (*event.Event, error)
	AttachSource(ctx context.Context, e *event.Event, source event.SourceReference) error
	SearchSimilar(ctx context.Context, embedding []float32, limit int, threshold float64) ([]SimilarEvent, error)
	ListByEditorialState(ctx context.Context, state event.EditorialState, limit int) ([]*event.Event, error)
}

type SimilarEvent struct {
	Event      *event.Event
	Similarity float64
}

type SourceRepository interface {
	Upsert(ctx context.Context, s *source.Source) error
	GetByID(ctx context.Context, id uuid.UUID) (*source.Source, error)
	GetByTelegramChannelID(ctx context.Context, channelID int64) (*source.Source, error)
	ListActive(ctx context.Context) ([]*source.Source, error)
	ListByChannelID(ctx context.Context, channelID uuid.UUID) ([]*source.Source, error)
}

type ChannelRepository interface {
	Create(ctx context.Context, c *channel.Channel) error
	Update(ctx context.Context, c *channel.Channel) error
	GetByID(ctx context.Context, id uuid.UUID) (*channel.Channel, error)
	GetByTelegramChannelID(ctx context.Context, channelID int64) (*channel.Channel, error)
	ListActive(ctx context.Context) ([]*channel.Channel, error)
	AssignSource(ctx context.Context, channelID, sourceID uuid.UUID) error
	UnassignSource(ctx context.Context, channelID, sourceID uuid.UUID) error
}

type ChannelMemoryRepository interface {
	GetByChannelID(ctx context.Context, channelID uuid.UUID) (*channel.Memory, error)
	Upsert(ctx context.Context, m *channel.Memory) error
}

type DraftRepository interface {
	Create(ctx context.Context, d *draft.Draft) error
	Update(ctx context.Context, d *draft.Draft) error
	GetByID(ctx context.Context, id uuid.UUID) (*draft.Draft, error)
	ListPending(ctx context.Context, channelID uuid.UUID, limit int) ([]*draft.Draft, error)
}

type PublicationRepository interface {
	Create(ctx context.Context, p *publication.Publication) error
	Update(ctx context.Context, p *publication.Publication) error
	GetByID(ctx context.Context, id uuid.UUID) (*publication.Publication, error)
	CountPublishedToday(ctx context.Context, channelID uuid.UUID) (int, error)
	LastPublishedAt(ctx context.Context, channelID uuid.UUID) (*time.Time, error)
}

type AnalyticsRepository interface {
	Create(ctx context.Context, s *analytics.Snapshot) error
	GetLatestByPublicationID(ctx context.Context, publicationID uuid.UUID) (*analytics.Snapshot, error)
}

type AdminRepository interface {
	GetByTelegramUserID(ctx context.Context, userID int64) (*admin.Admin, error)
	List(ctx context.Context) ([]*admin.Admin, error)
	Create(ctx context.Context, a *admin.Admin) error
	CreateAuditLog(ctx context.Context, log admin.AuditLog) error
}

type OutboxEvent struct {
	ID            uuid.UUID
	AggregateType string
	AggregateID   uuid.UUID
	EventType     string
	Payload       json.RawMessage
	CreatedAt     time.Time
}

type OutboxRepository interface {
	Insert(ctx context.Context, evt OutboxEvent) error
	FetchUnpublished(ctx context.Context, limit int) ([]OutboxEvent, error)
	MarkPublished(ctx context.Context, ids []uuid.UUID) error
}

type TransientTextStore interface {
	Store(ctx context.Context, contentHash, text string, ttl time.Duration) error
	Get(ctx context.Context, contentHash string) (string, error)
	Delete(ctx context.Context, contentHash string) error
}

type IdempotencyStore interface {
	Exists(ctx context.Context, service, key string) (bool, error)
	Set(ctx context.Context, service, key string, ttl time.Duration) error
}

type EventPublisher interface {
	Publish(ctx context.Context, subject string, payload []byte) error
}

type MessageConsumer interface {
	Subscribe(subject, durable string, handler func(ctx context.Context, data []byte) error) error
	Close() error
}

type UnitOfWork interface {
	WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error
}
