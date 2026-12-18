package migrations

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jmoiron/sqlx"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func withSearchPath(dsn, schema string) (string, error) {
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		u, err := url.Parse(dsn)
		if err != nil {
			return "", err
		}
		q := u.Query()
		q.Set("search_path", schema)
		u.RawQuery = q.Encode()
		return u.String(), nil
	}
	return dsn + " search_path=" + schema, nil
}

func openTestDB(t *testing.T) *sqlx.DB {
	t.Helper()
	baseDSN := os.Getenv("TEST_DATABASE_URL")
	if baseDSN == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	var b [8]byte
	_, err := rand.Read(b[:])
	require.NoError(t, err)
	schema := fmt.Sprintf("test_shard_migrations_%x", b)

	admin, err := sqlx.Open("postgres", baseDSN)
	require.NoError(t, err)
	ctx := context.Background()
	_, err = admin.ExecContext(ctx, "CREATE SCHEMA "+schema)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = admin.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		_ = admin.Close()
	})

	dsn, err := withSearchPath(baseDSN, schema)
	require.NoError(t, err)
	db, err := sqlx.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestRun(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	require.NoError(t, Run(ctx, db))
	// Running again must be a no-op.
	require.NoError(t, Run(ctx, db))

	for _, table := range []string{"files", "schema_migrations"} {
		var exists bool
		require.NoError(t, db.GetContext(ctx, &exists,
			`SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = $1)`,
			table))
		require.True(t, exists, "table %s should exist", table)
	}
	var hasChecksum bool
	require.NoError(t, db.GetContext(ctx, &hasChecksum,
		`SELECT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = 'files' AND column_name = 'checksum')`))
	require.True(t, hasChecksum)
	var applied int
	require.NoError(t, db.GetContext(ctx, &applied, `SELECT count(*) FROM schema_migrations`))
	require.Equal(t, 2, applied)
}
