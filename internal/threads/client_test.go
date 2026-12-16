package threads

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClientCreatePublishRefresh(t *testing.T) {
	const token = "super-secret-token"
	var mediaType, text, imageURL, creationID string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.NotContains(t, r.Header.Get("Authorization"), token)
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/threads"):
			if err := r.ParseForm(); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			assert.Equal(t, token, r.Form.Get("access_token"))
			mediaType = r.Form.Get("media_type")
			text = r.Form.Get("text")
			imageURL = r.Form.Get("image_url")
			_, _ = io.WriteString(w, `{"id":"creation-1"}`)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/threads_publish"):
			if err := r.ParseForm(); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			assert.Equal(t, token, r.Form.Get("access_token"))
			creationID = r.Form.Get("creation_id")
			_, _ = io.WriteString(w, `{"id":1789}`)
		case r.URL.Path == "/refresh_access_token":
			assert.Equal(t, "th_refresh_token", r.URL.Query().Get("grant_type"))
			assert.Equal(t, token, r.URL.Query().Get("access_token"))
			_, _ = io.WriteString(w, `{"access_token":"rotated-token","token_type":"bearer","expires_in":5184000}`)
		case strings.Contains(r.URL.Path, "/1789"):
			assert.Equal(t, token, r.URL.Query().Get("access_token"))
			assert.Equal(t, "permalink", r.URL.Query().Get("fields"))
			_, _ = io.WriteString(w, `{"id":"1789","permalink":"https://www.threads.net/@ediag/post/1"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	c := &Client{BaseURL: srv.URL, HTTP: srv.Client()}
	ctx := context.Background()

	id, err := c.CreateContainer(ctx, "user-1", token, Container{MediaType: "TEXT", Text: "Коротко"})
	require.NoError(t, err)
	assert.Equal(t, "creation-1", id)
	assert.Equal(t, "TEXT", mediaType)
	assert.Equal(t, "Коротко", text)
	assert.Empty(t, imageURL)

	id, err = c.CreateContainer(ctx, "user-1", token, Container{MediaType: "IMAGE", Text: "С фото", ImageURL: "https://cdn.example/a.jpg"})
	require.NoError(t, err)
	assert.Equal(t, "creation-1", id)
	assert.Equal(t, "IMAGE", mediaType)
	assert.Equal(t, "https://cdn.example/a.jpg", imageURL)

	media, err := c.Publish(ctx, "user-1", token, "creation-1")
	require.NoError(t, err)
	assert.Equal(t, "1789", media)
	assert.Equal(t, "creation-1", creationID)

	link, err := c.Permalink(ctx, token, media)
	require.NoError(t, err)
	assert.Equal(t, "https://www.threads.net/@ediag/post/1", link)

	fresh, exp, err := c.Refresh(ctx, token)
	require.NoError(t, err)
	assert.Equal(t, "rotated-token", fresh)
	assert.Equal(t, 5184000, exp)
}

func TestClientErrorsHideTheToken(t *testing.T) {
	const token = "super-secret-token"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/threads_publish"):
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `temporary access_token=`+token)
		case r.URL.Path == "/refresh_access_token":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"expired access_token=`+token+`","code":190}}`)
		default:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"bad parameter","code":100}}`)
		}
	}))
	t.Cleanup(srv.Close)
	c := &Client{BaseURL: srv.URL, HTTP: srv.Client()}
	ctx := context.Background()

	_, err := c.CreateContainer(ctx, "user-1", token, Container{MediaType: "TEXT", Text: "x"})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), token)
	var api *APIError
	require.ErrorAs(t, err, &api)
	assert.Equal(t, 400, api.Status)
	assert.False(t, api.Temporary())

	_, err = c.Publish(ctx, "user-1", token, "c1")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), token)
	require.ErrorAs(t, err, &api)
	assert.True(t, api.Temporary())

	_, _, err = c.Refresh(ctx, token)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), token)
	assert.Contains(t, err.Error(), "access_token=[redacted]")
}

func TestClientEmptyIDAndMissingImage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"id":null}`)
	}))
	t.Cleanup(srv.Close)
	c := &Client{BaseURL: srv.URL, HTTP: srv.Client()}
	ctx := context.Background()

	const token = "sekret-value"
	_, err := c.CreateContainer(ctx, "user-1", token, Container{MediaType: "TEXT", Text: "x"})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), token)

	_, err = c.Publish(ctx, "user-1", token, "c1")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), token)

	_, err = c.CreateContainer(ctx, "user-1", token, Container{MediaType: "IMAGE", Text: "x"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "image_url")
	assert.NotContains(t, err.Error(), token)

	_, _, err = c.Refresh(ctx, token)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), token)
}

func TestRedact(t *testing.T) {
	got := Redact("see access_token=super-secret-token and super-secret-token", "super-secret-token")
	assert.NotContains(t, got, "super-secret-token")
	assert.Contains(t, got, "access_token=[redacted]")
}
