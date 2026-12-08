package editorial

import (
	"context"
	"time"

	"github.com/timofey/newsroom/internal/application/messages"
	"github.com/timofey/newsroom/internal/application/ports"
	"github.com/timofey/newsroom/internal/domain/channel"
	"github.com/timofey/newsroom/internal/domain/draft"
	"github.com/timofey/newsroom/internal/domain/event"
	"github.com/timofey/newsroom/internal/domain/publication"
)

type TelegramPublisher interface {
	SendHTML(ctx context.Context, channelID int64, text, parseMode string) (int64, error)
}

type PublishDraftUseCase struct {
	drafts       ports.DraftRepository
	publications ports.PublicationRepository
	channels     ports.ChannelRepository
	events       ports.EventRepository
	telegram     TelegramPublisher
	outbox       *OutboxWriter
	actor        string
}

func NewPublishDraftUseCase(
	drafts ports.DraftRepository,
	publications ports.PublicationRepository,
	channels ports.ChannelRepository,
	events ports.EventRepository,
	telegram TelegramPublisher,
	outbox ports.OutboxRepository,
	actor string,
) *PublishDraftUseCase {
	return &PublishDraftUseCase{
		drafts:       drafts,
		publications: publications,
		channels:     channels,
		events:       events,
		telegram:     telegram,
		outbox:       NewOutboxWriter(outbox),
		actor:        actor,
	}
}

func (uc *PublishDraftUseCase) Handle(ctx context.Context, msg messages.DraftReady) error {
	d, err := uc.drafts.GetByID(ctx, msg.DraftID)
	if err != nil {
		return err
	}
	ch, err := uc.channels.GetByID(ctx, msg.ChannelID)
	if err != nil {
		return err
	}
	e, err := uc.events.GetByID(ctx, msg.EventID)
	if err != nil {
		return err
	}

	decision, reason, scheduledFor := uc.decide(ctx, ch, e)
	pub := publication.NewScheduled(d.ID, e.ID, ch.ID, decision, reason, scheduledFor)

	if decision == publication.DecisionNow && ch.AutoPublish {
		msgID, err := uc.telegram.SendHTML(ctx, ch.TelegramChannelID, d.Content.Text, d.Content.ParseMode)
		if err != nil {
			pub.Status = publication.StatusFailed
			pub.DecisionReason = err.Error()
			return uc.publications.Create(ctx, pub)
		}
		now := time.Now().UTC()
		pub.MarkPublished(msgID, now)
		if err := uc.publications.Create(ctx, pub); err != nil {
			return err
		}
		d.Status = draft.StatusPublished
		_ = uc.drafts.Update(ctx, d)
		e.PublicationStatus = event.PublicationPublished
		_ = uc.events.Update(ctx, e)
		return uc.outbox.Enqueue(ctx, "publication", pub.ID, SubjectPublicationCompleted, messages.PublicationCompleted{
			PublicationID:     pub.ID,
			EventID:           e.ID,
			ChannelID:         ch.ID,
			TelegramMessageID: msgID,
			PublishedAt:       now,
		})
	}

	if err := uc.publications.Create(ctx, pub); err != nil {
		return err
	}
	return uc.outbox.Enqueue(ctx, "publication", pub.ID, SubjectPublicationScheduled, messages.EventPayload{
		EventID: e.ID,
		Action:  string(decision),
	})
}

func (uc *PublishDraftUseCase) decide(ctx context.Context, ch *channel.Channel, e *event.Event) (publication.Decision, string, time.Time) {
	now := time.Now().UTC()
	if e.Importance < ch.MinImportance {
		return publication.DecisionHold, "below min importance", now.Add(24 * time.Hour)
	}
	if e.Importance > 0.9 {
		return publication.DecisionNow, "breaking news", now
	}
	count, _ := uc.publications.CountPublishedToday(ctx, ch.ID)
	if count >= ch.MaxPostsPerDay {
		return publication.DecisionDelayed, "daily limit reached", now.Add(2 * time.Hour)
	}
	last, _ := uc.publications.LastPublishedAt(ctx, ch.ID)
	if last != nil && now.Sub(*last) < ch.MinPublishInterval {
		return publication.DecisionDelayed, "rate limit", last.Add(ch.MinPublishInterval)
	}
	if ch.AutoPublish {
		return publication.DecisionNow, "auto publish", now
	}
	return publication.DecisionDelayed, "awaiting schedule", now.Add(30 * time.Minute)
}
