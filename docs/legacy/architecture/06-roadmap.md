# Roadmap разработки

## Фазы

```
Phase 0: Foundation          ████░░░░░░  Week 1-2
Phase 1: Ingestion           ████░░░░░░  Week 2-3
Phase 2: Editorial Core      ████████░░  Week 3-6
Phase 3: Publication         ████░░░░░░  Week 6-7
Phase 4: Analytics & Memory  ████░░░░░░  Week 7-8
Phase 5: Admin Bot           ████████░░  Week 8-10
Phase 6: Hardening           ████░░░░░░  Week 10-12
```

---

## Phase 0: Foundation (Week 1-2)

**Цель**: инфраструктурный каркас, на котором строятся все сервисы.

### Deliverables

- [ ] Monorepo structure (Go modules + Python subproject)
- [ ] Docker Compose: PostgreSQL + pgvector, Redis, NATS JetStream
- [ ] Shared `internal/` packages: config, logging, NATS client, PG pool
- [ ] Database migrations (000001–000009)
- [ ] Domain entities (pure Go, no infra deps)
- [ ] Repository interfaces (ports)
- [ ] Health check HTTP server template
- [ ] `.env.example` with all config vars
- [ ] CI: lint (golangci-lint), test, migrate check

### Exit Criteria

- `docker compose up` поднимает инфраструктуру
- Migrations apply cleanly
- Shared libs compile
- Domain unit tests pass

---

## Phase 1: Ingestion (Week 2-3)

**Цель**: получать сообщения из Telegram через User Account.

### Deliverables

- [ ] `telethon-collector` Python service
  - Session management (volume)
  - Channel auto-discovery
  - Message normalization → SourceSignal
  - NATS publish with idempotency
- [ ] `admin-bot` minimal: notify on new source discovered
- [ ] `api-gateway`: CRUD sources, channels (basic)
- [ ] Redis transient text storage
- [ ] Integration test: mock Telegram → NATS message

### Exit Criteria

- Join channel → source appears in DB
- New message → NATS event published
- Idempotent re-delivery handled

---

## Phase 2: Editorial Core (Week 3-6)

**Цель**: полный AI pipeline от dedup до draft.

### Sprint 2a: Dedup + Event Manager (Week 3-4)

- [ ] `duplicate-detector` service
- [ ] Embedding via OpenRouter
- [ ] pgvector similarity search
- [ ] `ai-orchestrator` skeleton
- [ ] Hermes `duplicate-agent` profile
- [ ] `event-manager` service
- [ ] Outbox relay
- [ ] `newsroom-mcp` v1 (search_similar_events, get_event, update_event)

### Sprint 2b: Merge + Fact Check (Week 4-5)

- [ ] `merge-worker` + Hermes merge-agent
- [ ] `fact-checker` + heuristic filters
- [ ] Hermes fact-checker-agent
- [ ] Event state machine enforcement
- [ ] Rejection flow

### Sprint 2c: Editor + Formatter (Week 5-6)

- [ ] `editor` service + per-channel prompts
- [ ] ChannelMemory read integration
- [ ] `formatter` service
- [ ] Telegram markup validator (Go)
- [ ] Hermes editor-agent + formatter-agent
- [ ] Draft persistence

### Exit Criteria

- 50 messages about same event → 1 Event → 1 Draft
- Ad/clickbait rejected
- Draft uses Telegram formatting features
- Full pipeline traceable in logs

---

## Phase 3: Publication (Week 6-7)

**Цель**: автономная публикация с scheduling.

### Deliverables

- [ ] `publisher` service
- [ ] Decision engine (Go rules + Hermes publisher-agent)
- [ ] Telegram Bot API integration (sendMessage, sendMediaGroup)
- [ ] Schedule management
- [ ] Digest queue compilation
- [ ] Rate limiting per channel
- [ ] Publication record + outbox

### Exit Criteria

- Auto-publish to test channel
- Schedule respected
- Digest combines 3+ events
- Breaking news bypasses schedule

---

## Phase 4: Analytics & Memory (Week 7-8)

**Цель**: замкнуть feedback loop.

### Deliverables

- [ ] `analytics` service
- [ ] Metrics collection (views, reactions, forwards)
- [ ] `memory-manager` service
- [ ] Hermes memory-agent
- [ ] ChannelMemory updates
- [ ] Publisher uses historical optimal times

### Exit Criteria

- Analytics snapshot 24h after publish
- Memory influences editor prompts
- Stats visible via API

---

## Phase 5: Admin Bot (Week 8-10)

**Цель**: полноценное управление через Telegram.

### Deliverables

- [ ] Main menu + navigation state machine
- [ ] 📢 Каналы — full settings (inline keyboards)
- [ ] 📥 Источники — assign/unassign
- [ ] 🤖 AI — model config, thresholds
- [ ] 📝 Черновики — preview, approve, reject
- [ ] 📚 История — timeline
- [ ] 📊 Статистика — charts (text-based)
- [ ] ⚙ Настройки — global config
- [ ] 👥 Администраторы — RBAC
- [ ] 📋 Логи — audit viewer
- [ ] Admin authentication (telegram_user_id whitelist)

### Exit Criteria

- All admin operations without CLI
- RBAC enforced
- Audit trail complete

---

## Phase 6: Hardening (Week 10-12)

**Цель**: production readiness.

### Deliverables

- [ ] OpenTelemetry distributed tracing
- [ ] Prometheus metrics + Grafana dashboards
- [ ] DLQ monitoring + replay tooling
- [ ] Load testing (1000 signals/hour)
- [ ] Circuit breakers (Hermes, OpenRouter, Telegram)
- [ ] Graceful shutdown verification
- [ ] Backup/restore procedures
- [ ] Security audit (secrets, session files)
- [ ] Documentation: runbook, deployment guide
- [ ] Protobuf migration for NATS messages

### Exit Criteria

- 24h soak test passes
- Recovery from each failure mode documented
- p95 ingest→publish < 3min

---

## Post-MVP Backlog

| Feature | Priority | Effort |
|---------|----------|--------|
| RSS collector adapter | P1 | M |
| X/Twitter collector | P2 | L |
| Multi-language events | P2 | M |
| A/B testing post formats | P2 | M |
| Web dashboard (optional) | P3 | L |
| Kubernetes Helm charts | P2 | M |
| Multi-tenant isolation | P3 | L |

---

## Принципы реализации по этапам

1. **Каждый этап — deployable increment**
2. **После каждого этапа — architecture review**
3. **Refactoring window 10% времени этапа**
4. **No TODO, no stubs — feature flags вместо заглушек**
5. **Test coverage: domain 90%+, services 70%+**

## Риски

| Risk | Mitigation |
|------|------------|
| Telethon session ban | Rate limiting, human-like delays, backup account |
| LLM costs | Tiered models: cheap for dedup, premium for editor |
| Hermes instability | Circuit breaker + OpenRouter direct fallback |
| Telegram API changes | Formatter abstraction layer, entity validator |
| Embedding drift | Periodic re-index job, model version in metadata |

## Команда (рекомендация)

| Role | Focus |
|------|-------|
| Go Developer | Pipeline services, domain, infra |
| Python Developer | Telethon collector |
| AI Engineer | Hermes profiles, prompts, MCP tools |
| DevOps | Docker, CI/CD, monitoring |

MVP возможен с 1-2 fullstack + AI engineer part-time.
