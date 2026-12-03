package database

import (
	"context"
	"fmt"
	"strconv"
	"time"
	"wwfc/common"

	"github.com/jackc/pgx/v4/pgxpool"
)

type Connection struct {
	pool *pgxpool.Pool
	ctx  context.Context
	call time.Duration // per-call budget (callCtx); 0 = DefaultCallTimeout
}

// Per-call limits (SEC-144 server side, ops audit 2026-12-02). The database role has statement_timeout 8 s,
// lock_timeout 4 s and idle_in_transaction_session_timeout 30 s; no query may legitimately run longer than 8 s.
// Every Connection method takes its context from callCtx: the caller's context (WithContext: a request deadline)
// bounded by DefaultCallTimeout, which also bounds waiting for a free pool connection (pgxpool v4 has no acquire
// timeout of its own: Acquire honours the context). A request handler therefore gets its answer, or an error it
// can answer with, well inside 10 s. Migrations use MigrateTimeout per statement batch.
const (
	DefaultCallTimeout = 9 * time.Second
	MigrateTimeout     = 60 * time.Second
	// Pool size per process module (each server module opens its own pool; ~9 pools x 8 stays well under the
	// default max_connections of 100). Idle connections are closed so a quiet module holds few.
	DefaultMaxConns    = 8
	poolMaxConnIdle    = 5 * time.Minute
	poolMaxConnLife    = time.Hour
	poolHealthInterval = time.Minute
)

// callCtx: the context of one Connection method call (see DefaultCallTimeout). Always defer cancel.
func (c *Connection) callCtx() (context.Context, context.CancelFunc) {
	d := c.call
	if d <= 0 {
		d = DefaultCallTimeout
	}
	parent := c.ctx
	if parent == nil {
		parent = context.Background()
	}
	return context.WithTimeout(parent, d)
}

// migrateCtx: a longer budget for schema setup at start (CREATE INDEX on a large table). The role's
// statement_timeout still applies to each statement.
func (c *Connection) migrateCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), MigrateTimeout)
}

func Start(config common.Config) Connection {
	return StartBounded(config, Bounds{})
}

// Bounds tightens every connection of a pool below the role's own limits (zero field = the role setting). For request
// paths that must answer quickly (the NAS Nd actions: the stage-0 loader cancels a request after 30 s, so the server
// answers or closes within 10 s): Statement and Lock are the Postgres statement_timeout / lock_timeout (the server ends
// the statement with an error), IdleInTx is idle_in_transaction_session_timeout, Connect bounds opening a connection.
// Start sets no session limits, but no pool is unbounded: the role's 8 s / 4 s / 30 s apply everywhere, every call is
// cut at DefaultCallTimeout (callCtx) and migrations at MigrateTimeout. wwfc purge works in batches that fit 8 s.
type Bounds struct {
	Statement, Lock, IdleInTx, Connect time.Duration
	// MaxConns: pool size (0 = DefaultMaxConns).
	MaxConns int32
}

func StartBounded(config common.Config, b Bounds) Connection {
	conn := Connection{
		ctx: context.Background(),
	}

	dbString := fmt.Sprintf("postgres://%s:%s@%s/%s", config.Username, config.Password, config.DatabaseAddress, config.DatabaseName)
	dbConf, err := pgxpool.ParseConfig(dbString)
	if err != nil {
		panic(err)
	}
	b.apply(dbConf)

	ctx, cancel := context.WithTimeout(conn.ctx, 15*time.Second)
	defer cancel()
	conn.pool, err = pgxpool.ConnectConfig(ctx, dbConf)
	if err != nil {
		panic(err)
	}

	return conn
}

func (b Bounds) apply(dbConf *pgxpool.Config) {
	ms := func(d time.Duration) string { return strconv.FormatInt(d.Milliseconds(), 10) }
	if b.Statement > 0 {
		dbConf.ConnConfig.RuntimeParams["statement_timeout"] = ms(b.Statement)
	}
	if b.Lock > 0 {
		dbConf.ConnConfig.RuntimeParams["lock_timeout"] = ms(b.Lock)
	}
	if b.IdleInTx > 0 {
		dbConf.ConnConfig.RuntimeParams["idle_in_transaction_session_timeout"] = ms(b.IdleInTx)
	}
	if b.Connect > 0 {
		dbConf.ConnConfig.ConnectTimeout = b.Connect
	} else {
		dbConf.ConnConfig.ConnectTimeout = 5 * time.Second
	}
	dbConf.MaxConns = DefaultMaxConns
	if b.MaxConns > 0 {
		dbConf.MaxConns = b.MaxConns
	}
	dbConf.MaxConnIdleTime = poolMaxConnIdle
	dbConf.MaxConnLifetime = poolMaxConnLife
	dbConf.HealthCheckPeriod = poolHealthInterval
}

// WithContext: the same pool, every call made through the copy uses ctx (a deadline cancels the query on the client
// side too, so a lost database connection can't hold the caller past it).
func (c *Connection) WithContext(ctx context.Context) *Connection {
	return &Connection{pool: c.pool, ctx: ctx, call: c.call}
}

func (c *Connection) Close() {
	if c != nil && c.pool != nil {
		c.pool.Close()
	}
}
