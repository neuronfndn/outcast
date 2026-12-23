// Package db owns the SQLite database: opening, migrating and transactions.
package db

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"runtime"

	"github.com/pressly/goose/v3"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/neuronfndn/outcast/internal/db/dbq"
)

//go:embed migrations/*.sql
var migrations embed.FS

// DB has one writer connection, because SQLite allows one writer at a time,
// and a pool of readers that never block on it.
type DB struct {
	w, r *sql.DB
	read *dbq.Queries
}

func Open(ctx context.Context, path string) (*DB, error) {
	open := func(mode string, conns int) (*sql.DB, error) {
		q := url.Values{"_pragma": {"busy_timeout(10000)", "journal_mode(WAL)", "synchronous(FULL)", "foreign_keys(1)"}}
		if mode == "ro" {
			q.Add("_pragma", "query_only(1)")
		} else {
			q.Set("_txlock", "immediate")
		}
		d, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path, RawQuery: q.Encode()}).String())
		if err != nil {
			return nil, err
		}
		d.SetMaxOpenConns(conns)
		d.SetMaxIdleConns(conns)
		return d, nil
	}
	w, err := open("rw", 1)
	if err != nil {
		return nil, err
	}
	if err := migrate(ctx, w); err != nil {
		w.Close()
		return nil, fmt.Errorf("migrate %s: %w", path, err)
	}
	r, err := open("ro", max(4, runtime.NumCPU()))
	if err != nil {
		w.Close()
		return nil, err
	}
	return &DB{w: w, r: r, read: dbq.New(r)}, nil
}

func migrate(ctx context.Context, d *sql.DB) error {
	sub, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return err
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, d, sub)
	if err != nil {
		return err
	}
	// Up would say nothing about migrations that it does not know.
	if have, know, err := p.GetVersions(ctx); err != nil {
		return err
	} else if have > know {
		return fmt.Errorf("a newer version of Outcast made this database (%d, this one knows %d): use that version, or go back to a backup from before the update", have, know)
	}
	_, err = p.Up(ctx)
	return err
}

// Backup writes a complete copy to path, which must not exist. The database
// stays in use meanwhile.
func (d *DB) Backup(ctx context.Context, path string) error {
	c, err := d.r.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	// The pool forbids writes, and SQLite counts this as one.
	if _, err := c.ExecContext(ctx, "PRAGMA query_only = 0"); err != nil {
		return err
	}
	defer c.ExecContext(context.WithoutCancel(ctx), "PRAGMA query_only = 1")
	_, err = c.ExecContext(ctx, "VACUUM INTO ?", path)
	return err
}

func (d *DB) Close() error { return errors.Join(d.r.Close(), d.w.Close()) }

// Read returns queries on the read pool. Writes through it fail.
func (d *DB) Read() *dbq.Queries { return d.read }

// Tx runs fn in a write transaction. fn must use only the queries it is given:
// there is a single writer, so a nested Tx would deadlock.
func (d *DB) Tx(ctx context.Context, fn func(q *dbq.Queries) error) error {
	tx, err := d.w.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(dbq.New(tx)); err != nil {
		return err
	}
	return tx.Commit()
}

// IsUnique reports whether err is a uniqueness violation.
func IsUnique(err error) bool {
	var e *sqlite.Error
	return errors.As(err, &e) &&
		(e.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE || e.Code() == sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY)
}
