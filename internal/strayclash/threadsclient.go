package strayclash

import (
	"context"
	"errors"
	"net/http"

	"github.com/timofey/newsroom/internal/config"
	"github.com/timofey/newsroom/internal/threads"
)

type ThreadsClient struct{ base, user, token string }

func Clients(cfg *config.Config) (*XClient, *ThreadsClient) {
	return &XClient{cfg, "https://api.x.com/2"}, &ThreadsClient{"https://graph.threads.net", cfg.StrayThreadsUserID, cfg.StrayThreadsAccessToken}
}

func (c *ThreadsClient) VerifyMe(ctx context.Context) (Account, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", c.base+"/v1.0/me?fields=id,username", nil)
	if err != nil {
		return Account{}, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	var a Account
	_, err = request(req, &a)
	if err == nil && (a.ID == "" || a.ID != c.user) {
		return Account{}, errors.New("unexpected Threads account")
	}
	return a, err
}

func (c *ThreadsClient) api() *threads.Client {
	return &threads.Client{HTTP: transport, BaseURL: c.base}
}

func (c *ThreadsClient) PublishText(ctx context.Context, text string) (string, error) {
	api := c.api()
	id, err := api.CreateContainer(ctx, c.user, c.token, threads.Container{MediaType: "TEXT", Text: text})
	if err != nil {
		return "", errors.New("failed to create Threads container")
	}
	id, err = api.Publish(ctx, c.user, c.token, id)
	if err != nil {
		return "", errors.New("failed to publish on Threads")
	}
	return id, nil
}
