package publisher

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/timofey/newsroom/internal/telegram/telegramtest"
	"github.com/timofey/newsroom/internal/testdb"
)

func TestTickHoldsUpdateUntilOriginalLeavesQueue(t *testing.T) {
	t.Run("original scheduled", func(t *testing.T) {
		pool := testdb.Open(t)
		tg := telegramtest.New(t)
		orig := insertDuePost(t, pool)
		upd := insertDueUpdate(t, pool, orig, 0.95)
		pub := testPublisher(pool, tg)

		require.NoError(t, pub.Tick(context.Background()))
		assert.Equal(t, "published", lookupPostStatus(t, pool, orig))
		assert.Equal(t, "scheduled", lookupPostStatus(t, pool, upd), "update waits while the original is still scheduled")
		assert.Len(t, tg.Calls("sendMessage"), 1)
	})

	t.Run("original sending", func(t *testing.T) {
		pool := testdb.Open(t)
		tg := telegramtest.New(t)
		orig := insertDuePost(t, pool)
		_, err := pool.Exec(context.Background(), `UPDATE posts SET status='sending' WHERE id=$1`, orig)
		require.NoError(t, err)
		upd := insertDueUpdate(t, pool, orig, 0.95)
		pub := testPublisher(pool, tg)

		require.NoError(t, pub.Tick(context.Background()))
		assert.Equal(t, "sending", lookupPostStatus(t, pool, orig))
		assert.Equal(t, "scheduled", lookupPostStatus(t, pool, upd), "update waits while the original is still sending")
		assert.Empty(t, tg.Calls("sendMessage"))
	})
}

func insertDueUpdate(t *testing.T, pool *pgxpool.Pool, orig int64, importance float64) int64 {
	t.Helper()
	ctx := context.Background()
	var storyID, id int64
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO stories (title, status) VALUES ('upd','routed') RETURNING id`).Scan(&storyID))
	now := time.Now()
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO posts (story_id, channel_id, text, status, importance, not_before, expires_at, update_of)
		VALUES ($1,'ednews','Обновление','scheduled',$2,$3,$4,$5) RETURNING id`,
		storyID, importance, now.Add(-time.Minute), now.Add(6*time.Hour), orig).Scan(&id))
	return id
}

func lookupPostStatus(t *testing.T, pool *pgxpool.Pool, id int64) string {
	t.Helper()
	var status string
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT status FROM posts WHERE id=$1`, id).Scan(&status))
	return status
}
