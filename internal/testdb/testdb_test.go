package testdb

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

func TestUniqueViolationOnExtension(t *testing.T) {
	wrapped := fmt.Errorf("create: %w", &pgconn.PgError{Code: "23505", ConstraintName: "pg_extension_name_index"})
	require.True(t, isUniqueViolation(wrapped))
	require.False(t, isUniqueViolation(&pgconn.PgError{Code: "42P01"}))
	require.False(t, isUniqueViolation(errors.New(`duplicate key value violates unique constraint "pg_extension_name_index"`)))
}

// TestConcurrentVectorExtension runs the same CREATE EXTENSION several
// sessions at once. Without the advisory lock this hits
// pg_extension_name_index (SQLSTATE 23505) under go test ./... .
func TestConcurrentVectorExtension(t *testing.T) {
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	const n = 8
	errCh := make(chan error, n)
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx := context.Background()
			conn, err := pgx.Connect(ctx, base)
			if err != nil {
				errCh <- err
				return
			}
			defer func() { _ = conn.Close(context.Background()) }()
			if err := lockVector(ctx, conn); err != nil {
				errCh <- err
				return
			}
			defer unlockVector(conn)
			errCh <- createVectorExtension(ctx, conn)
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		require.NoError(t, err)
	}
}
