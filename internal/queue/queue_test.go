package queue_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/timofey/newsroom/internal/queue"
	"github.com/timofey/newsroom/internal/testdb"
)

func TestBackoff(t *testing.T) {
	assert.Equal(t, 30*time.Second, queue.Backoff(1))
	assert.Equal(t, 60*time.Second, queue.Backoff(2))
	assert.Equal(t, 4*time.Minute, queue.Backoff(4))
	assert.Equal(t, time.Hour, queue.Backoff(20))
}

func TestQueueLifecycle(t *testing.T) {
	pool := testdb.Open(t)
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	ok, err := queue.Enqueue(ctx, pool, "a", map[string]int{"n": 1}, queue.Options{DedupKey: "k1"})
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = queue.Enqueue(ctx, pool, "a", map[string]int{"n": 2}, queue.Options{DedupKey: "k1"})
	require.NoError(t, err)
	assert.False(t, ok, "dedup key makes enqueue idempotent")

	// Enqueue inside a rolled back transaction leaves nothing behind.
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	_, err = queue.Enqueue(ctx, tx, "a", nil, queue.Options{DedupKey: "rollback"})
	require.NoError(t, err)
	require.NoError(t, tx.Rollback(ctx))

	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM jobs`).Scan(&n))
	assert.Equal(t, 1, n)

	w := queue.NewWorker(pool, "test", log)
	calls := 0
	w.Handle("a", func(ctx context.Context, job queue.Job) error {
		calls++
		if calls == 1 {
			return errors.New("transient")
		}
		return nil
	})
	ran, err := w.RunOnce(ctx)
	require.NoError(t, err)
	assert.True(t, ran)

	var st, lastErr string
	var attempts int
	var runAt time.Time
	require.NoError(t, pool.QueryRow(ctx, `SELECT status, attempts, last_error, run_at FROM jobs WHERE dedup_key='k1'`).Scan(&st, &attempts, &lastErr, &runAt))
	assert.Equal(t, "queued", st)
	assert.Equal(t, 1, attempts)
	assert.Contains(t, lastErr, "transient")
	assert.WithinDuration(t, time.Now().Add(30*time.Second), runAt, 5*time.Second)

	ran, err = w.RunOnce(ctx)
	require.NoError(t, err)
	assert.False(t, ran, "backoff delays the retry")

	_, err = pool.Exec(ctx, `UPDATE jobs SET run_at=now()`)
	require.NoError(t, err)
	ran, err = w.RunOnce(ctx)
	require.NoError(t, err)
	assert.True(t, ran)
	require.NoError(t, pool.QueryRow(ctx, `SELECT status FROM jobs WHERE dedup_key='k1'`).Scan(&st))
	assert.Equal(t, "done", st)
}

func TestQueueDeadRetryAtAndLease(t *testing.T) {
	pool := testdb.Open(t)
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	w := queue.NewWorker(pool, "test", log)
	var dead []int64
	w.OnDead = func(_ context.Context, j queue.Job, _ error) { dead = append(dead, j.ID) }
	w.Handle("perm", func(context.Context, queue.Job) error { return &queue.Permanent{Err: errors.New("bad input")} })
	w.Handle("later", func(context.Context, queue.Job) error {
		return &queue.RetryAt{At: time.Now().Add(time.Hour), Reason: "budget"}
	})
	w.Handle("boom", func(context.Context, queue.Job) error { panic("boom") })

	_, err := queue.Enqueue(ctx, pool, "perm", nil, queue.Options{DedupKey: "p"})
	require.NoError(t, err)
	_, err = w.RunOnce(ctx)
	require.NoError(t, err)
	var st string
	require.NoError(t, pool.QueryRow(ctx, `SELECT status FROM jobs WHERE dedup_key='p'`).Scan(&st))
	assert.Equal(t, "dead", st)
	assert.Len(t, dead, 1)

	var id int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT id FROM jobs WHERE dedup_key='p'`).Scan(&id))
	ok, err := queue.Retry(ctx, pool, id)
	require.NoError(t, err)
	assert.True(t, ok)

	_, err = pool.Exec(ctx, `DELETE FROM jobs`)
	require.NoError(t, err)
	_, err = queue.Enqueue(ctx, pool, "later", nil, queue.Options{DedupKey: "l"})
	require.NoError(t, err)
	_, err = w.RunOnce(ctx)
	require.NoError(t, err)
	var attempts int
	var runAt time.Time
	require.NoError(t, pool.QueryRow(ctx, `SELECT status, attempts, run_at FROM jobs WHERE dedup_key='l'`).Scan(&st, &attempts, &runAt))
	assert.Equal(t, "queued", st)
	assert.Equal(t, 0, attempts, "RetryAt does not burn an attempt")
	assert.WithinDuration(t, time.Now().Add(time.Hour), runAt, time.Minute)

	_, err = queue.Enqueue(ctx, pool, "boom", nil, queue.Options{DedupKey: "b"})
	require.NoError(t, err)
	_, err = w.RunOnce(ctx)
	require.NoError(t, err)
	require.NoError(t, pool.QueryRow(ctx, `SELECT status FROM jobs WHERE dedup_key='b'`).Scan(&st))
	assert.Equal(t, "dead", st, "a panic is permanent")

	// Expired lease: another worker takes the job over.
	_, err = queue.Enqueue(ctx, pool, "later", nil, queue.Options{DedupKey: "lease"})
	require.NoError(t, err)
	j, err := w.Claim(ctx, "crashed")
	require.NoError(t, err)
	require.NotNil(t, j)
	_, err = pool.Exec(ctx, `UPDATE jobs SET locked_until=now()-interval '1 second' WHERE id=$1`, j.ID)
	require.NoError(t, err)
	j2, err := w.Claim(ctx, "other")
	require.NoError(t, err)
	require.NotNil(t, j2)
	assert.Equal(t, j.ID, j2.ID)
	assert.Equal(t, 2, j2.Attempts)

	// Lease expired on the last attempt: Cleanup buries it.
	_, err = pool.Exec(ctx, `UPDATE jobs SET locked_until=now()-interval '1 second', max_attempts=2 WHERE id=$1`, j.ID)
	require.NoError(t, err)
	j3, err := w.Claim(ctx, "third")
	require.NoError(t, err)
	assert.Nil(t, j3)
	_, err = queue.Cleanup(ctx, pool, time.Hour)
	require.NoError(t, err)
	require.NoError(t, pool.QueryRow(ctx, `SELECT status FROM jobs WHERE id=$1`, j.ID).Scan(&st))
	assert.Equal(t, "dead", st)
}
