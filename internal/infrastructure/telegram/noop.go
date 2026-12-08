package telegram

import "context"

type NoopPublisher struct{}

func NewNoopPublisher() *NoopPublisher { return &NoopPublisher{} }

func (n *NoopPublisher) SendHTML(ctx context.Context, channelID int64, text, parseMode string) (int64, error) {
	_ = ctx
	_ = channelID
	_ = text
	_ = parseMode
	return 0, nil
}
