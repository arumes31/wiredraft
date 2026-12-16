package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	connectTimeout            = 10 * time.Second
	instanceLockCheckInterval = 15 * time.Second
)

// OpenDatabase creates and verifies a bounded PostgreSQL connection pool. An
// empty URL lets pgx read PGHOST, PGPORT, PGDATABASE, PGUSER, and PGPASSWORD.
func OpenDatabase(ctx context.Context, url string) (*pgxpool.Pool, error) {
	return openPool(ctx, url, 20)
}

// OpenAuthDatabase creates the small pool that persists authentication state.
// Topology transactions re-check the session while they hold a connection, so
// an authentication save must never wait for a connection from their pool.
func OpenAuthDatabase(ctx context.Context, url string) (*pgxpool.Pool, error) {
	return openPool(ctx, url, 2)
}

func openPool(ctx context.Context, url string, maxConns int32) (*pgxpool.Pool, error) {
	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parsing database configuration: %w", err)
	}
	config.MaxConns = maxConns
	config.MinIdleConns = 1
	config.MaxConnLifetime = 30 * time.Minute
	config.MaxConnIdleTime = 5 * time.Minute
	config.HealthCheckPeriod = time.Minute
	// pgx fills MinIdleConns in the background on a context detached from
	// connectCtx, so bound each connection attempt directly; otherwise a
	// stalled server keeps that attempt (and pool.Close) alive past startup.
	if t := config.ConnConfig.ConnectTimeout; t <= 0 || t > connectTimeout {
		config.ConnConfig.ConnectTimeout = connectTimeout
	}

	connectCtx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(connectCtx, config)
	if err != nil {
		return nil, fmt.Errorf("opening database pool: %w", err)
	}
	if err := pool.Ping(connectCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("pinging database: %w", err)
	}
	return pool, nil
}

// instanceLockKey is the session-level advisory lock that marks the single
// WireDraft process allowed to use a database.
const instanceLockKey int64 = 0x5749524544524654 // "WIREDRFT"

// ErrInstanceRunning reports that another WireDraft process holds the lock.
var ErrInstanceRunning = errors.New("another WireDraft instance is already using this database")

// AcquireInstanceLock takes a dedicated connection out of the pool and holds a
// session advisory lock on it for the life of the process. Sessions and the
// authentication state are process-local and written whole, so a second
// replica would silently lose updates; this makes it fail at startup instead.
// The lock is released by the returned function or when the process exits.
//
// The lock vanishes silently if its connection dies (database restart,
// failover, a dropped idle TCP session) while the pool reconnects and keeps
// serving. The returned channel therefore receives an error once a periodic
// check of the lock connection fails, so the caller can stop serving before a
// second replica takes over the database.
func AcquireInstanceLock(ctx context.Context, pool *pgxpool.Pool) (func(), <-chan error, error) {
	pooled, err := pool.Acquire(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("acquiring instance lock connection: %w", err)
	}
	conn := pooled.Hijack()
	var acquired bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, instanceLockKey).Scan(&acquired); err != nil {
		_ = conn.Close(context.Background())
		return nil, nil, fmt.Errorf("taking instance lock: %w", err)
	}
	if !acquired {
		_ = conn.Close(context.Background())
		return nil, nil, ErrInstanceRunning
	}
	lost := make(chan error, 1)
	stop := make(chan struct{})
	stopped := make(chan struct{})
	// The goroutine owns conn: pgx connections are not safe for concurrent use.
	// It lives for the whole process, so it must not inherit the startup context.
	go func() { // #nosec G118 -- process-lifetime watcher, stopped by release.
		defer close(stopped)
		defer func() { _ = conn.Close(context.Background()) }()
		ticker := time.NewTicker(instanceLockCheckInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				// A session advisory lock lives exactly as long as its session,
				// so a live connection proves the lock is still held.
				checkContext, cancel := context.WithTimeout(context.Background(), connectTimeout)
				err := conn.Ping(checkContext)
				cancel()
				if err != nil {
					lost <- fmt.Errorf("instance lock lost: %w", err)
					return
				}
			}
		}
	}()
	var once sync.Once
	release := func() {
		once.Do(func() {
			close(stop)
			<-stopped
		})
	}
	return release, lost, nil
}
