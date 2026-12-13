# Domain Model (DDD)

## Aggregate: Event (Root)

Центральная сущность системы. Все входящие сигналы converg'ятся в Event.

```go
// Conceptual — не production code
type Event struct {
    ID                 uuid.UUID
    Title              string
    Summary            string
    Sources            []SourceReference   // refs, not full messages
    Media              []MediaAsset
    Embedding          []float32           // pgvector
    Entities           []Entity
    Importance         float64             // 0.0–1.0
    Confidence         float64             // 0.0–1.0
    EditorialState     EditorialState
    PublicationStatus  PublicationStatus
    RelatedEvents      []uuid.UUID
    History            []EventRevision
    Metadata           EventMetadata
    ChannelTargets     []uuid.UUID         // candidate channels
    CreatedAt          time.Time
    UpdatedAt          time.Time
    Version            int                 // optimistic locking
}
```

### SourceReference (Value Object)

**Не храним текст сообщения permanently.** Храним:

```go
type SourceReference struct {
    SourceID      uuid.UUID
    ExternalMsgID int64           // Telegram message_id
    Excerpt       string          // max 500 chars для audit
    FetchedAt     time.Time
    ContentHash   string          // SHA256 normalized text
    Reliability   float64         // source weight
}
```

Полный текст доступен только transiently в pipeline (in-memory / Redis TTL 24h) для AI-обработки. После merge — discard.

### EventRevision (Value Object)

```go
type EventRevision struct {
    At          time.Time
    Action      string   // "source_added", "merged", "fact_checked", "edited"
    Actor       string   // service name or agent profile
    Snapshot    json.RawMessage
}
```

## Aggregate: Channel

Целевой Telegram-канал для публикации.

```go
type Channel struct {
    ID                    uuid.UUID
    TelegramChannelID     int64
    Title                 string
    AutoPublish           bool
    Schedule              PublishSchedule
    MaxPostsPerDay        int
    MinPublishInterval    time.Duration
    Style                 ChannelStyle
    Tone                  string
    TargetLength          LengthPreset
    MinImportance         float64
    FeatureFlags          ChannelFeatures
    SourceIDs             []uuid.UUID
    IsActive              bool
}

type ChannelFeatures struct {
    PremiumEmoji          bool
    Tables                bool
    ExpandableBlockquote  bool
    NewEntities           bool
    Digests               bool
    MergeSimilarEvents    bool
}
```

## Aggregate: Source

Telegram-канал как источник новостей.

```go
type Source struct {
    ID                  uuid.UUID
    TelegramChannelID   int64
    Username            string
    Title               string
    ReliabilityScore    float64
    DiscoveredAt        time.Time   // auto when User Account joins
    IsActive            bool
}
```

## Entity: Draft

Отформатированный пост перед публикацией.

```go
type Draft struct {
    ID              uuid.UUID
    EventID         uuid.UUID
    ChannelID       uuid.UUID
    Content         FormattedContent
    MediaGroup      []MediaAsset
    InlineKeyboard  *InlineKeyboard
    Status          DraftStatus
    CreatedAt       time.Time
}
```

## Entity: Publication

```go
type Publication struct {
    ID                  uuid.UUID
    DraftID             uuid.UUID
    EventID             uuid.UUID
    ChannelID           uuid.UUID
    TelegramMessageID   int64
    PublishedAt         time.Time
    ScheduledFor        *time.Time
    Decision            PublishDecision  // now, delayed, digest, merged
    DecisionReason      string
}
```

## Aggregate: ChannelMemory

```go
type ChannelMemory struct {
    ID              uuid.UUID
    ChannelID       uuid.UUID
    BestPublications []MemoryEntry
    FailedPatterns   []MemoryEntry
    StyleHints       []string
    PreferredWords   []string
    AvoidWords       []string
    AdminPreferences map[string]string
    UpdatedAt        time.Time
}
```

## Domain Events (internal)

| Event | Trigger |
|-------|---------|
| `SourceSignalReceived` | Telethon collector |
| `EventCreated` | New unique event |
| `EventEnriched` | Source added to existing |
| `EventMerged` | Multiple events combined |
| `EventFactChecked` | Verification complete |
| `EventEdited` | Editorial text ready |
| `EventFormatted` | Telegram markup ready |
| `PublicationScheduled` | Publisher decision |
| `PublicationCompleted` | Message sent |
| `AnalyticsCollected` | Metrics snapshot |
| `MemoryUpdated` | Learning applied |

## Ubiquitous Language

| Term | Definition |
|------|------------|
| **Event** | Единая новостная единица, агрегат домена |
| **SourceSignal** | Ephemeral входящий сигнал из источника |
| **Draft** | Готовый к публикации контент для конкретного канала |
| **Publication** | Факт публикации в Telegram |
| **Editorial State** | Стадия обработки в pipeline |
| **Importance** | AI-оценка новостной значимости |
| **Confidence** | Уверенность в достоверности фактов |
