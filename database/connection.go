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
}

func Start(config common.Config) Connection {
	return StartBounded(config, Bounds{})
}

// Bounds limits every connection of a pool (zero field = no limit). For request paths that must answer quickly (the
// NAS Nd actions: the stage-0 loader cancels a request after 30 s, so the server answers or closes within 10 s):
// Statement and Lock are the Postgres statement_timeout / lock_timeout (the server ends the statement with an error),
// IdleInTx is idle_in_transaction_session_timeout (a transaction left open never holds locks for long), Connect bounds
// opening a connection. Long jobs (wwfc purge, the API / admin pool, schema setup) use Start: no limits.
type Bounds struct {
	Statement, Lock, IdleInTx, Connect time.Duration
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

	conn.pool, err = pgxpool.ConnectConfig(conn.ctx, dbConf)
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
	}
}

// WithContext: the same pool, every call made through the copy uses ctx (a deadline cancels the query on the client
// side too, so a lost database connection can't hold the caller past it).
func (c *Connection) WithContext(ctx context.Context) *Connection {
	return &Connection{pool: c.pool, ctx: ctx}
}

func (c *Connection) Close() {
	if c != nil && c.pool != nil {
		c.pool.Close()
	}
}
