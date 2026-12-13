# Service Catalog

Каждый сервис — отдельный deployable unit с одной ответственностью.

## Service Matrix

| Service | Language | Responsibility | Consumes | Produces |
|---------|----------|----------------|----------|----------|
| `telethon-collector` | Python | User Account ingestion | Telegram MTProto | `ingest.signal.received` |
| `duplicate-detector` | Go | Embedding + similarity + LLM verify | `ingest.signal.received` | `editorial.duplicate.resolved` |
| `event-manager` | Go | Event CRUD, source attach, state | `editorial.duplicate.resolved` | `editorial.event.updated` |
| `merge-worker` | Go | Multi-source merge orchestration | `editorial.event.updated` | `editorial.event.merged` |
| `fact-checker` | Go | Quality/ad/clickbait/fact verify | `editorial.event.merged` | `editorial.event.verified` |
| `editor` | Go | Authorial post generation | `editorial.event.verified` | `editorial.event.edited` |
| `formatter` | Go | Telegram markup optimization | `editorial.event.edited` | `editorial.draft.ready` |
| `publisher` | Go | Publish decision + execution | `editorial.draft.ready` | `publication.completed` |
| `analytics` | Go | Post metrics collection | `publication.completed` | `analytics.snapshot.created` |
| `memory-manager` | Go | Learning from analytics | `analytics.snapshot.created` | updates `channel_memories` |
| `admin-bot` | Go | Telegram admin UI | user callbacks | api-gateway calls |
| `api-gateway` | Go | REST/gRPC for admin operations | HTTP | PostgreSQL |
| `ai-orchestrator` | Go | Hermes task dispatch + result | internal AI requests | AI responses |
| `newsroom-mcp` | Go | MCP tools for Hermes agents | MCP protocol | domain operations |

---

## 1. telethon-collector (Python)

**Единственный Python-сервис** — изоляция MTProto.

Responsibilities:
- Maintain Telethon session (volume-mounted)
- Listen new messages in subscribed channels
- Auto-discover channels when User Account joins
- Normalize to `SourceSignal` protobuf/JSON
- Publish to NATS with idempotency key `telegram:{channel_id}:{message_id}`
- Emit `admin.source.discovered` when new channel detected

Does NOT:
- Store messages in DB
- Call LLM
- Make editorial decisions

---

## 2. duplicate-detector

Pipeline step 1 — **запрещено сравнивать только текст**.

Algorithm:
1. Compute embedding (OpenRouter embedding model via ai-orchestrator)
2. pgvector cosine search: top-K candidates (threshold 0.82)
3. If candidates exist → Hermes **Duplicate Agent** semantic verification
4. Output: `{ action: "attach"|"create", event_id?, confidence }`

Hermes Duplicate Agent prompt:
- Compare semantic equivalence, not lexical similarity
- Return structured JSON: same_event, reason, suggested_title

---

## 3. event-manager

Owns Event aggregate persistence.

Actions:
- `create` — new Event from signal
- `attach` — add SourceReference to existing Event
- Update importance (rolling average from sources)
- Append EventRevision to history
- Trigger next pipeline stage via outbox

Concurrency: optimistic locking on `Event.version`.

---

## 4. merge-worker

Activates when Event has 2+ sources OR related events detected.

Hermes **Merge Agent**:
- Input: excerpts from all sources (transient)
- Output: unified title, summary, facts[], conflicting_claims[]
- Rule: prefer higher-reliability sources; flag conflicts for fact-checker

Does NOT publish — only enriches Event.

---

## 5. fact-checker

Multi-stage verification:

1. **Heuristic filter** (Go, no LLM): known ad patterns, referral links
2. **Hermes Fact Checker Agent**:
   - Is this advertisement? → reject
   - Is this clickbait? → reject or downgrade
   - Are claims supported by 2+ sources? → adjust confidence
   - Hallucination guard: only facts present in sources

Output: `{ passed: bool, confidence, rejection_reason?, cleaned_facts[] }`

---

## 6. editor

**НЕ переписывает** — создаёт новый авторский пост.

Inputs:
- Confirmed facts only
- Channel style/tone/length from Channel config
- ChannelMemory hints

Hermes **Editor Agent**:
- System prompt per channel template
- Structured output: `{ headline, body, key_points[], attribution_style }`
- Strict constraint: every sentence traceable to fact ID

One Event → N Drafts (one per eligible Channel).

---

## 7. formatter

Maximizes Telegram capabilities.

Hermes **Formatter Agent** + Go Telegram markup validator:

Auto-selects:
- Premium Emoji placement
- MarkdownV2 tables
- Expandable blockquotes (`<blockquote expandable>`)
- Bullet/numbered lists
- Inline links with preview control
- Media group layout
- Inline keyboard (optional "Read more", source links)

Go validates:
- Entity nesting rules
- Message length limits (4096)
- Media group constraints (2-10 items)

Output: `FormattedContent` with `parse_mode`, entities[], media[].

---

## 8. publisher

**Autonomous decision engine** — не просто cron.

Inputs:
- Draft ready
- Channel schedule + max posts + interval
- Current queue depth
- Event importance vs channel min_importance
- Recent publications (avoid spam)
- Similar pending events (merge into digest?)

Decision matrix (Go rules + Hermes **Publisher Agent** for edge cases):

| Condition | Decision |
|-----------|----------|
| importance < min | `hold` |
| similar events pending + digest enabled | `digest` |
| rate limit hit | `schedule` (optimal slot) |
| breaking news (importance > 0.9) | `now` |
| default | `schedule` (ML-optimized time from analytics) |

Executes via Telegram Bot API `sendMessage` / `sendMediaGroup`.

---

## 9. analytics

Scheduled + event-driven collection:

Metrics:
- Views (via Telegram stats if available, else proxy signals)
- Reactions count/types
- Forwards
- Comments (if discussion group linked)
- Subscriber delta (periodic poll)
- Button CTR (callback query tracking)

Publishes `analytics.snapshot.created` → feeds memory-manager.

---

## 10. memory-manager

Hermes **Memory Manager Agent** + deterministic updates:

Learns:
- Best performing post patterns (structure, length, emoji density)
- Style per channel
- Words correlating with engagement
- Failed post anti-patterns
- Admin override preferences (from bot interactions)

Updates `ChannelMemory` aggregate. Memory injected into Editor/Formatter/Publisher prompts.

---

## 11. admin-bot

Telegram Bot — **no Mini App**.

UI Pattern: Inline Keyboard state machine + callback data encoding.

Menus:
- 📢 Каналы — CRUD, per-channel settings
- 📥 Источники — list discovered, assign to channels
- 🤖 AI — model selection, agent toggles, importance thresholds
- 📝 Черновики — preview, approve, reject, edit trigger
- 📚 История — published events timeline
- 📊 Статистика — aggregated analytics
- ⚙ Настройки — global config
- 👥 Администраторы — RBAC
- 📋 Логи — audit trail viewer

Uses `api-gateway` — no direct DB access.

---

## 12. ai-orchestrator

Bridge between Go pipeline and Hermes.

```go
type AIOrchestrator interface {
    Invoke(ctx context.Context, req AIRequest) (AIResponse, error)
}

type AIRequest struct {
    AgentProfile string            // "duplicate", "merge", "editor", ...
    Input        json.RawMessage
    IdempotencyKey string
    Timeout      time.Duration
}
```

Implementation options (ordered by preference):
1. Hermes Kanban task create + poll/wait
2. Hermes gateway HTTP API
3. Direct OpenRouter fallback (circuit breaker when Hermes down)

---

## 13. newsroom-mcp

MCP server exposing domain tools for Hermes agents:

| Tool | Description |
|------|-------------|
| `search_similar_events` | pgvector query |
| `get_event` | fetch Event by ID |
| `update_event_fields` | controlled field updates |
| `get_channel_config` | style, limits |
| `get_channel_memory` | learned preferences |
| `list_pending_drafts` | publisher context |
| `get_analytics_summary` | recent performance |
| `reject_event` | mark rejected with reason |

Agents use tools instead of hallucinating domain state.

---

## Hermes Agent Profiles

| Profile | Model (via OpenRouter) | Tools |
|---------|------------------------|-------|
| `duplicate-agent` | fast/cheap (e.g. gemini-flash) | search_similar_events |
| `merge-agent` | balanced | get_event, update_event_fields |
| `fact-checker-agent` | balanced + strict JSON | get_event |
| `editor-agent` | creative (claude/gpt) | get_channel_config, get_channel_memory |
| `formatter-agent` | balanced | get_channel_config |
| `publisher-agent` | fast | list_pending_drafts, get_analytics_summary |
| `memory-agent` | balanced | get_analytics_summary, get_channel_memory |

Configured in `deployments/hermes/agents/*.yaml`.

---

## Cross-Cutting Concerns

### Idempotency
Redis key: `idempotency:{service}:{key}` TTL 72h.

### Retry
Exponential backoff: 1s, 2s, 4s, 8s, max 5 attempts.
Dead letter subject: `newsroom.dlq.{original_subject}`.

### Health Checks
Each service: `GET /healthz` (liveness), `GET /readyz` (NATS + PG + Redis).

### Logging
Structured JSON: `{ "level", "service", "trace_id", "event_id", "msg" }`.
OpenTelemetry trace propagation via NATS headers.

### Graceful Shutdown
1. Stop accepting new NATS messages
2. Wait in-flight (timeout 30s)
3. Close connections
