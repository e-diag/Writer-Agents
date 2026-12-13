// Package queue is a small durable job queue on top of Postgres.
//
// Guarantees:
//   - Enqueue can run inside the caller's transaction, so a state change and
//     the job it triggers are committed atomically (no separate outbox).
//   - A job is claimed with a lease (locked_until). If a worker dies, the lease
//     expires and another worker picks the job up again (at-least-once).
//   - dedup_key makes enqueueing idempotent.
//   - Failed jobs are retried with exponential backoff and end up "dead" after
//     max_attempts, which triggers the OnDead hook (used for alerts).
package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Execer is satisfied by *pgxpool.Pool, pgx.Tx and *pgx.Conn.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Job is a claimed unit of work.
type Job struct {
	ID          int64
	Kind        string
	Payload     json.RawMessage
	Attempts    int
	MaxAttempts int
}

// Options for Enqueue.
type Options struct {
	DedupKey    string
	RunAt       time.Time
	MaxAttempts int
}

// Enqueue inserts a job. With a DedupKey, a second enqueue of the same key is
// a no-op and returns false.
func Enqueue(ctx context.Context, ex Execer, kind string, payload any, opt Options) (bool, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return false, fmt.Errorf("marshal payload: %w", err)
	}
	runAt := opt.RunAt
	if runAt.IsZero() {
		runAt = time.Now()
	}
	maxAttempts := opt.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 6
	}
	var key any
	if opt.DedupKey != "" {
		key = opt.DedupKey
	}
	tag, err := ex.Exec(ctx, `
		INSERT INTO jobs (kind, payload, dedup_key, run_at, max_attempts)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (dedup_key) DO NOTHING`,
		kind, raw, key, runAt, maxAttempts)
	if err != nil {
		return false, fmt.Errorf("enqueue %s: %w", kind, err)
	}
	return tag.RowsAffected() == 1, nil
}

// RetryAt can be returned by a handler to reschedule a job without counting
// the attempt as a failure (for example when the daily LLM budget is spent).
type RetryAt struct {
	At     time.Time
	Reason string
}

func (r *RetryAt) Error() string { return "retry at " + r.At.Format(time.RFC3339) + ": " + r.Reason }

// Permanent marks an error that must not be retried.
type Permanent struct{ Err error }

func (p *Permanent) Error() string { return "permanent: " + p.Err.Error() }
func (p *Permanent) Unwrap() error { return p.Err }

// Handler processes one job.
type Handler func(ctx context.Context, job Job) error

// Worker pool that claims and runs jobs.
type Worker struct {
	pool     *pgxpool.Pool
	name     string
	lease    time.Duration
	handlers map[string]Handler
	log      *slog.Logger
	// OnDead is called after a job exhausted its attempts.
	OnDead func(ctx context.Context, job Job, err error)
	// Idle is how long to sleep when the queue is empty.
	Idle time.Duration
}

// NewWorker creates a worker. name identifies the process in locked_by.
func NewWorker(pool *pgxpool.Pool, name string, log *slog.Logger) *Worker {
	return &Worker{
		pool:     pool,
		name:     name,
		lease:    5 * time.Minute,
		handlers: map[string]Handler{},
		log:      log,
		Idle:     time.Second,
	}
}

// Handle registers a handler for a job kind.
func (w *Worker) Handle(kind string, h Handler) { w.handlers[kind] = h }

// Kinds returns registered job kinds.
func (w *Worker) Kinds() []string {
	out := make([]string, 0, len(w.handlers))
	for k := range w.handlers {
		out = append(out, k)
	}
	return out
}

// Run starts n concurrent loops and blocks until ctx is cancelled and all
// in-flight jobs are finished.
func (w *Worker) Run(ctx context.Context, n int) {
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			w.loop(ctx, fmt.Sprintf("%s/%d", w.name, i))
		}(i)
	}
	wg.Wait()
}

func (w *Worker) loop(ctx context.Context, id string) {
	for ctx.Err() == nil {
		job, err := w.Claim(ctx, id)
		if err != nil {
			if ctx.Err() == nil {
				w.log.Error("claim job", "err", err)
			}
			sleep(ctx, 5*time.Second)
			continue
		}
		if job == nil {
			sleep(ctx, w.Idle)
			continue
		}
		// In-flight jobs get their own context so shutdown lets them finish.
		jobCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), w.lease-10*time.Second)
		w.execute(jobCtx, id, *job)
		cancel()
	}
}

func (w *Worker) execute(ctx context.Context, lockID string, job Job) {
	h, ok := w.handlers[job.Kind]
	var err error
	if !ok {
		err = &Permanent{Err: fmt.Errorf("no handler for kind %q", job.Kind)}
	} else {
		err = safeCall(ctx, h, job)
	}
	if err == nil {
		if _, e := w.pool.Exec(ctx, `UPDATE jobs SET status='done', locked_until=NULL, last_error='', updated_at=now() WHERE id=$1 AND locked_by=$2`, job.ID, lockID); e != nil {
			w.log.Error("complete job", "job", job.ID, "err", e)
		}
		return
	}
	var retry *RetryAt
	if errors.As(err, &retry) {
		_, e := w.pool.Exec(ctx, `UPDATE jobs SET status='queued', attempts=GREATEST(attempts-1,0), run_at=$3, locked_until=NULL, last_error=$4, updated_at=now() WHERE id=$1 AND locked_by=$2`,
			job.ID, lockID, retry.At, retry.Reason)
		if e != nil {
			w.log.Error("reschedule job", "job", job.ID, "err", e)
		}
		return
	}
	var perm *Permanent
	dead := errors.As(err, &perm) || job.Attempts >= job.MaxAttempts
	if dead {
		w.log.Error("job dead", "job", job.ID, "kind", job.Kind, "attempts", job.Attempts, "err", err)
		if _, e := w.pool.Exec(ctx, `UPDATE jobs SET status='dead', locked_until=NULL, last_error=$3, updated_at=now() WHERE id=$1 AND locked_by=$2`, job.ID, lockID, err.Error()); e != nil {
			w.log.Error("mark job dead", "job", job.ID, "err", e)
		}
		if w.OnDead != nil {
			w.OnDead(ctx, job, err)
		}
		return
	}
	delay := Backoff(job.Attempts)
	w.log.Warn("job failed, will retry", "job", job.ID, "kind", job.Kind, "attempt", job.Attempts, "in", delay, "err", err)
	if _, e := w.pool.Exec(ctx, `UPDATE jobs SET status='queued', run_at=now()+$3::interval, locked_until=NULL, last_error=$4, updated_at=now() WHERE id=$1 AND locked_by=$2`,
		job.ID, lockID, delay.String(), err.Error()); e != nil {
		w.log.Error("requeue job", "job", job.ID, "err", e)
	}
}

func safeCall(ctx context.Context, h Handler, job Job) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = &Permanent{Err: fmt.Errorf("panic: %v", r)}
		}
	}()
	return h(ctx, job)
}

// Claim takes the next runnable job (or an expired lease) atomically.
func (w *Worker) Claim(ctx context.Context, lockID string) (*Job, error) {
	kinds := w.Kinds()
	row := w.pool.QueryRow(ctx, `
		UPDATE jobs SET status='running', attempts=attempts+1, locked_by=$1,
		       locked_until=now()+$2::interval, updated_at=now()
		WHERE id = (
			SELECT id FROM jobs
			WHERE kind = ANY($3) AND (
			      (status='queued' AND run_at <= now())
			   OR (status='running' AND locked_until < now() AND attempts < max_attempts))
			ORDER BY run_at
			LIMIT 1
			FOR UPDATE SKIP LOCKED)
		RETURNING id, kind, payload, attempts, max_attempts`,
		lockID, w.lease.String(), kinds)
	var j Job
	if err := row.Scan(&j.ID, &j.Kind, &j.Payload, &j.Attempts, &j.MaxAttempts); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &j, nil
}

// RunOnce claims and runs a single job. It reports whether a job was found.
// Tests and one-off tools use it; services use Run.
func (w *Worker) RunOnce(ctx context.Context) (bool, error) {
	id := w.name + "/once"
	job, err := w.Claim(ctx, id)
	if err != nil || job == nil {
		return false, err
	}
	w.execute(ctx, id, *job)
	return true, nil
}

// Backoff returns the retry delay after the given attempt (1-based).
func Backoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	d := time.Duration(math.Pow(2, float64(attempt-1))) * 30 * time.Second
	if d > time.Hour {
		d = time.Hour
	}
	return d
}

// Cleanup removes finished jobs older than keep. It also buries jobs whose
// lease expired after the last allowed attempt (the worker crashed on them).
func Cleanup(ctx context.Context, pool *pgxpool.Pool, keep time.Duration) (int64, error) {
	if _, err := pool.Exec(ctx, `UPDATE jobs SET status='dead', locked_until=NULL, last_error='lease expired on last attempt', updated_at=now()
		WHERE status='running' AND locked_until < now() AND attempts >= max_attempts`); err != nil {
		return 0, err
	}
	tag, err := pool.Exec(ctx, `DELETE FROM jobs WHERE status='done' AND updated_at < now()-$1::interval`, keep.String())
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// Retry moves a dead job back to the queue.
func Retry(ctx context.Context, pool *pgxpool.Pool, id int64) (bool, error) {
	tag, err := pool.Exec(ctx, `UPDATE jobs SET status='queued', attempts=0, run_at=now(), last_error='', updated_at=now() WHERE id=$1 AND status='dead'`, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
