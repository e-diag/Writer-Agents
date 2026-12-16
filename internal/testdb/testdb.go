// Package testdb gives integration tests an isolated, migrated schema in the
// database from TEST_DATABASE_URL. Tests are skipped when it is not set.
package testdb

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/timofey/newsroom/internal/db"
)

// vectorLockA and vectorLockB are the advisory-lock key for creating the
// pgvector extension. CREATE EXTENSION IF NOT EXISTS is not safe when several
// test packages run it at once: both sessions pass the existence check and
// one then fails with SQLSTATE 23505 on pg_extension_name_index.
const (
	vectorLockA int32 = 748392015
	vectorLockB int32 = 165543210
)

// Open creates a fresh schema, applies migrations and returns a pool bound
// to it. The schema is dropped when the test ends.
func Open(t *testing.T) *pgxpool.Pool {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	registered := false
	defer func() {
		if !registered {
			admin.Close()
		}
	}()

	schema := fmt.Sprintf("t_%d", rand.Int64N(1<<40))
	dsn, err := withSearchPath(base, schema)
	if err != nil {
		t.Fatal(err)
	}

	lockConn, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lockConn.Close(context.Background()) }()

	// Hold the lock across extension creation and migrations. The first
	// migration also runs CREATE EXTENSION, so releasing the lock in between
	// would let two packages race again.
	if err := lockVector(ctx, lockConn); err != nil {
		t.Fatal(err)
	}
	defer unlockVector(lockConn)

	if err := createVectorExtension(ctx, lockConn); err != nil {
		t.Fatal(err)
	}
	if _, err := lockConn.Exec(ctx, `CREATE SCHEMA `+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), `DROP SCHEMA IF EXISTS `+schema+` CASCADE`)
		admin.Close()
	})
	registered = true
	if err := db.Migrate(ctx, dsn, "up"); err != nil {
		t.Fatal(err)
	}
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func withSearchPath(base, schema string) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("search_path", schema+",public")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func lockVector(ctx context.Context, conn *pgx.Conn) error {
	_, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1, $2)`, vectorLockA, vectorLockB)
	return err
}

func unlockVector(conn *pgx.Conn) {
	_, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1, $2)`, vectorLockA, vectorLockB)
}

// createVectorExtension installs pgvector. A unique violation means another
// session created it in the same moment; that is success once the extension
// is visible.
func createVectorExtension(ctx context.Context, conn *pgx.Conn) error {
	_, err := conn.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS vector`)
	if err == nil || !isUniqueViolation(err) {
		return err
	}
	var exists bool
	if qerr := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'vector')`).Scan(&exists); qerr != nil {
		return qerr
	}
	if !exists {
		return fmt.Errorf("create extension vector: %w", err)
	}
	return nil
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
