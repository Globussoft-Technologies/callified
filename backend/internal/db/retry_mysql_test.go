package db

import (
	"database/sql"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"
)

func TestRetrySchemaAndConcurrentEnqueueMySQL(t *testing.T) {
	dsn := os.Getenv("CALLIFIED_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("CALLIFIED_TEST_MYSQL_DSN not configured")
	}
	cfg, err := mysql.ParseDSN(dsn)
	require.NoError(t, err)
	require.True(t, cfg.Net == "tcp" && (strings.HasPrefix(cfg.Addr, "127.0.0.1:") || strings.HasPrefix(cfg.Addr, "localhost:")), "use a local disposable MySQL server")
	cfg.DBName = ""
	admin, err := sql.Open("mysql", cfg.FormatDSN())
	require.NoError(t, err)
	defer admin.Close()
	for _, mode := range []string{"missing", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			schema := fmt.Sprintf("callified_retry_e2e_%d", time.Now().UnixNano())
			_, err := admin.Exec("CREATE DATABASE " + schema)
			require.NoError(t, err)
			defer admin.Exec("DROP DATABASE " + schema)
			cfg.DBName = schema
			pool, err := sql.Open("mysql", cfg.FormatDSN())
			require.NoError(t, err)
			defer pool.Close()
			pool.SetMaxOpenConns(8)
			d := &DB{pool: pool}
			exec := func(q string) {
				t.Helper()
				_, err := pool.Exec(q)
				require.NoError(t, err)
			}
			exec("CREATE TABLE campaigns (id BIGINT PRIMARY KEY, org_id BIGINT, auto_retry_enabled TINYINT(1), status VARCHAR(16)) ENGINE=InnoDB")
			exec("CREATE TABLE call_logs (id BIGINT PRIMARY KEY, org_id BIGINT, campaign_id BIGINT, lead_id BIGINT) ENGINE=InnoDB")
			if mode == "legacy" {
				exec(`CREATE TABLE call_retries (id BIGINT AUTO_INCREMENT PRIMARY KEY, lead_id BIGINT, campaign_id BIGINT,
					org_id BIGINT, attempt_number INT DEFAULT 1, retry_after DATETIME NOT NULL,
					attempts INT, max_attempts INT, status VARCHAR(16), next_attempt_at DATETIME,
					created_at DATETIME DEFAULT CURRENT_TIMESTAMP) ENGINE=InnoDB`)
				exec("INSERT INTO call_retries (lead_id,campaign_id,org_id,status,next_attempt_at,retry_after) VALUES (2,3,4,'pending',NOW(),NOW()),(2,3,4,'exhausted',NOW(),NOW())")
			}
			require.NoError(t, d.EnsureRetrySafetyColumns())
			require.NoError(t, d.EnsureRetrySafetyColumns(), "startup can safely run again")
			if mode == "legacy" {
				var preserved int
				require.NoError(t, pool.QueryRow("SELECT COUNT(*) FROM call_retries WHERE retry_after IS NOT NULL AND retry_after=next_attempt_at").Scan(&preserved))
				require.Equal(t, 2, preserved, "migration must preserve historical retry schedules")
			}
			exec("INSERT INTO campaigns VALUES (3,4,1,'active')")
			exec("INSERT INTO call_logs VALUES (9,4,3,2,1),(10,4,3,2,1),(11,4,3,2,0)")
			next := time.Now().Add(-time.Minute)
			id, err := d.CreateRetry(2, 3, 4, 3, next, 11)
			require.NoError(t, err)
			require.Zero(t, id, "human call must not enqueue")

			const workers = 16
			type result struct {
				id, source int64
				err        error
			}
			start := make(chan struct{})
			results := make(chan result, workers)
			var wg sync.WaitGroup
			for i := 0; i < workers; i++ {
				source := int64(9 + i%2)
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					id, err := d.CreateRetry(2, 3, 4, 3, next, source)
					results <- result{id: id, source: source, err: err}
				}()
			}
			close(start)
			wg.Wait()
			close(results)
			var queued []result
			for r := range results {
				require.NoError(t, r.err)
				if r.id != 0 {
					queued = append(queued, r)
				}
			}
			require.Len(t, queued, 1, "simultaneous callbacks must create a single retry chain")
			pending, err := d.GetPendingRetries()
			require.NoError(t, err)
			require.Len(t, pending, 1)
			claimed, err := d.ClaimRetry(queued[0].id, 4)
			require.NoError(t, err)
			require.True(t, claimed)
			claimed, err = d.ClaimRetry(queued[0].id, 4)
			require.NoError(t, err)
			require.False(t, claimed)

			require.NoError(t, d.UpdateRetryStatus(queued[0].id, "exhausted"))
			id, err = d.CreateRetry(2, 3, 4, 3, next, 19-queued[0].source)
			require.NoError(t, err)
			require.Zero(t, id, "an exhausted chain still blocks another retry chain")
			require.NoError(t, d.UpdateRetryStatus(queued[0].id, "completed"))
			id, err = d.CreateRetry(2, 3, 4, 3, next, queued[0].source)
			require.NoError(t, err)
			require.Zero(t, id, "late duplicate must not reopen a completed chain")
			id, err = d.CreateRetry(2, 3, 4, 3, next, 19-queued[0].source)
			require.NoError(t, err)
			require.NotZero(t, id, "another genuine call can queue after completion")
		})
	}
}
