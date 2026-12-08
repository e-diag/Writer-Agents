package nats

import (
	"context"
	"fmt"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/timofey/newsroom/internal/application/ports"
)

const (
	SubjectPrefix = "newsroom"
	StreamName    = "NEWSROOM"
)

type Client struct {
	nc         *nats.Conn
	js         jetstream.JetStream
	stream     jetstream.Stream
	streamName string
}

func NewClient(ctx context.Context, url, streamName string) (*Client, error) {
	nc, err := nats.Connect(url,
		nats.Name("newsroom"),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(2*time.Second),
	)
	if err != nil {
		return nil, fmt.Errorf("connect nats: %w", err)
	}

	js, err := jetstream.New(nc)
	if err != nil {
		nc.Close()
		return nil, fmt.Errorf("jetstream: %w", err)
	}

	cfg := jetstream.StreamConfig{
		Name:      streamName,
		Subjects:  []string{SubjectPrefix + ".>"},
		Retention: jetstream.LimitsPolicy,
		MaxAge:    7 * 24 * time.Hour,
		Storage:   jetstream.FileStorage,
		Replicas:  1,
	}

	stream, err := js.CreateOrUpdateStream(ctx, cfg)
	if err != nil {
		nc.Close()
		return nil, fmt.Errorf("create stream: %w", err)
	}

	return &Client{nc: nc, js: js, stream: stream, streamName: streamName}, nil
}

func (c *Client) Close() {
	if c.nc != nil {
		c.nc.Close()
	}
}

func (c *Client) Ping(_ context.Context) error {
	if !c.nc.IsConnected() {
		return fmt.Errorf("nats not connected")
	}
	return nil
}

type Publisher struct {
	js jetstream.JetStream
}

func NewPublisher(c *Client) *Publisher {
	return &Publisher{js: c.js}
}

func (p *Publisher) Publish(ctx context.Context, subject string, payload []byte) error {
	_, err := p.js.Publish(ctx, subject, payload)
	if err != nil {
		return fmt.Errorf("publish %s: %w", subject, err)
	}
	return nil
}

var _ ports.EventPublisher = (*Publisher)(nil)

type Consumer struct {
	js         jetstream.JetStream
	streamName string
}

func NewConsumer(c *Client) *Consumer {
	return &Consumer{js: c.js, streamName: c.streamName}
}

func (c *Consumer) Subscribe(subject, durable string, handler func(ctx context.Context, data []byte) error) error {
	consumer, err := c.js.CreateOrUpdateConsumer(context.Background(), c.streamName, jetstream.ConsumerConfig{
		Durable:       durable,
		FilterSubject: subject,
		AckPolicy:     jetstream.AckExplicitPolicy,
		AckWait:       60 * time.Second,
		MaxDeliver:    5,
	})
	if err != nil {
		return fmt.Errorf("create consumer: %w", err)
	}

	_, err = consumer.Consume(func(msg jetstream.Msg) {
		if err := handler(context.Background(), msg.Data()); err != nil {
			_ = msg.Nak()
			return
		}
		_ = msg.Ack()
	})
	return err
}

func (c *Consumer) Close() error {
	return nil
}

var _ ports.MessageConsumer = (*Consumer)(nil)

func Subject(parts ...string) string {
	return SubjectPrefix + "." + join(parts)
}

func join(parts []string) string {
	result := parts[0]
	for _, p := range parts[1:] {
		result += "." + p
	}
	return result
}
