package analytics

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/timofey/newsroom/internal/testdb"
)

func TestLoadWeekPostsScalarMedia(t *testing.T) {
	pool := testdb.Open(t)
	ctx := context.Background()
	_, err := pool.Exec(ctx, `INSERT INTO channels (id, chat, title) VALUES ('ednews', '@ediagNews', 'eDNews')`)
	require.NoError(t, err)

	insert := func(media string) {
		t.Helper()
		var storyID int64
		require.NoError(t, pool.QueryRow(ctx, `INSERT INTO stories (title, status) VALUES ('s','routed') RETURNING id`).Scan(&storyID))
		_, err := pool.Exec(ctx, `
			INSERT INTO posts (story_id, channel_id, text, media, status, not_before, expires_at, published_at)
			VALUES ($1, 'ednews', 'текст', $2::jsonb, 'published', now(), now() + interval '1 hour', now())`,
			storyID, media)
		require.NoError(t, err)
	}
	insert(`null`)
	insert(`42`)
	insert(`"photo"`)
	insert(`[]`)
	insert(`[{"kind":"photo","path":"a.jpg"}]`)

	got, err := (&Service{Pool: pool}).loadWeekPosts(ctx)
	require.NoError(t, err, "jsonb_array_length must not run on a scalar")
	var withMedia, without int
	for _, p := range got["ednews"] {
		if p.HasMedia {
			withMedia++
		} else {
			without++
		}
	}
	assert.Equal(t, 1, withMedia)
	assert.Equal(t, 4, without)
}
