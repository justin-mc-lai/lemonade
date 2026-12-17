package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"

	"github.com/lemonade-app/lemonade/internal/domain"
	_ "modernc.org/sqlite"
)

type Config struct {
	Dir    string
	DBName string
}

type DB struct {
	dir     string
	path    string
	lock    *fileLock
	write   *sql.DB
	read    *sql.DB
	closeMu sync.Mutex
	closed  bool
}

type Migration struct {
	Version int
	Name    string
	SQL     string
}

func Open(cfg Config) (*DB, error) {
	if cfg.Dir == "" || cfg.DBName == "" {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	if err := os.Chmod(cfg.Dir, 0o700); err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	lock, err := acquireFileLock(filepath.Join(cfg.Dir, cfg.DBName+".lock"))
	if err != nil {
		return nil, err
	}
	dbPath := filepath.Join(cfg.Dir, cfg.DBName+".db")
	dsn := "file:" + url.PathEscape(dbPath) + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)&_pragma=synchronous(FULL)&_txlock=immediate"
	writeDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		lock.release()
		return nil, domain.Err(domain.CodeInternal)
	}
	writeDB.SetMaxOpenConns(1)
	writeDB.SetMaxIdleConns(1)
	readDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		_ = writeDB.Close()
		lock.release()
		return nil, domain.Err(domain.CodeInternal)
	}
	readDB.SetMaxOpenConns(4)
	readDB.SetMaxIdleConns(4)
	if err := writeDB.Ping(); err != nil {
		_ = writeDB.Close()
		_ = readDB.Close()
		lock.release()
		return nil, domain.Err(domain.CodeInternal)
	}
	if err := readDB.Ping(); err != nil {
		_ = writeDB.Close()
		_ = readDB.Close()
		lock.release()
		return nil, domain.Err(domain.CodeInternal)
	}
	d := &DB{dir: cfg.Dir, path: dbPath, lock: lock, write: writeDB, read: readDB}
	if err := d.checkPragmas(); err != nil {
		_ = d.Close()
		return nil, err
	}
	_ = os.Chmod(dbPath, 0o600)
	return d, nil
}

func (d *DB) checkPragmas() error {
	checks := []struct {
		pragma string
		want   string
	}{
		{"journal_mode", "wal"},
		{"foreign_keys", "1"},
		{"synchronous", "2"},
	}
	for _, c := range checks {
		var got string
		if err := d.write.QueryRow("PRAGMA " + c.pragma).Scan(&got); err != nil {
			return domain.Err(domain.CodeInternal)
		}
		if got != c.want {
			return domain.Err(domain.CodeInternal)
		}
	}
	var timeout int
	if err := d.write.QueryRow("PRAGMA busy_timeout").Scan(&timeout); err != nil || timeout != 5000 {
		return domain.Err(domain.CodeInternal)
	}
	return nil
}

func (d *DB) Path() string { return d.path }
func (d *DB) Dir() string  { return d.dir }

func (d *DB) WriteDB() *sql.DB { return d.write }
func (d *DB) ReadDB() *sql.DB  { return d.read }

func (d *DB) WithWriteTx(ctx context.Context, fn func(tx *sql.Tx) error) (err error) {
	tx, err := d.write.BeginTx(ctx, nil)
	if err != nil {
		return domain.Err(domain.CodeInternal)
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
	}()
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return domain.Err(domain.CodeInternal)
	}
	return nil
}

func (d *DB) WithReadTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := d.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return domain.Err(domain.CodeInternal)
	}
	defer func() { _ = tx.Rollback() }()
	return fn(tx)
}

func (d *DB) Close() error {
	d.closeMu.Lock()
	defer d.closeMu.Unlock()
	if d.closed {
		return nil
	}
	d.closed = true
	var first error
	if d.read != nil {
		if err := d.read.Close(); err != nil && first == nil {
			first = err
		}
	}
	if d.write != nil {
		if err := d.write.Close(); err != nil && first == nil {
			first = err
		}
	}
	d.lock.release()
	if first != nil {
		return domain.Err(domain.CodeInternal)
	}
	return nil
}

func Migrate(ctx context.Context, db *DB, migrations []Migration) error {
	if len(migrations) == 0 {
		return domain.Err(domain.CodeInvalidPayload)
	}
	seen := map[int]bool{}
	for i, m := range migrations {
		if m.Version != i+1 || m.Name == "" || m.SQL == "" || seen[m.Version] {
			return domain.Err(domain.CodeInvalidPayload)
		}
		seen[m.Version] = true
	}
	return db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
			version INTEGER PRIMARY KEY,
			name TEXT NOT NULL,
			applied_at INTEGER NOT NULL
		)`); err != nil {
			return domain.Err(domain.CodeInternal)
		}
		rows, err := tx.QueryContext(ctx, `SELECT version, name FROM schema_migrations ORDER BY version`)
		if err != nil {
			return domain.Err(domain.CodeInternal)
		}
		type applied struct {
			version int
			name    string
		}
		var existing []applied
		for rows.Next() {
			var a applied
			if err := rows.Scan(&a.version, &a.name); err != nil {
				_ = rows.Close()
				return domain.Err(domain.CodeInternal)
			}
			existing = append(existing, a)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return domain.Err(domain.CodeInternal)
		}
		_ = rows.Close()
		if len(existing) > len(migrations) {
			return domain.Err(domain.CodeUnknownMigration)
		}
		for i, a := range existing {
			if a.version != i+1 || a.name != migrations[i].Name {
				return domain.Err(domain.CodeUnknownMigration)
			}
		}
		for i := len(existing); i < len(migrations); i++ {
			m := migrations[i]
			if _, err := tx.ExecContext(ctx, m.SQL); err != nil {
				return fmt.Errorf("migration %d: %w", m.Version, domain.Err(domain.CodeInternal))
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version, name, applied_at) VALUES(?,?,?)`, m.Version, m.Name, domain.NowMillis(nil)); err != nil {
				return domain.Err(domain.CodeInternal)
			}
		}
		return nil
	})
}

func IsUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	var e *domain.Error
	if errors.As(err, &e) {
		return false
	}
	s := err.Error()
	for i := 0; i+5 < len(s); i++ {
		if s[i:i+5] == "UNIQU" || s[i:i+8] == "constrai" {
			return true
		}
	}
	return false
}
