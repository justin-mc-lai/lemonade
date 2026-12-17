package store

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func openTestDB(t *testing.T) *DB {
	t.Helper()
	db, err := Open(Config{Dir: t.TempDir(), DBName: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestOpenPragmasAndLock(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(Config{Dir: dir, DBName: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var journal string
	if err := db.WriteDB().QueryRow("PRAGMA journal_mode").Scan(&journal); err != nil || journal != "wal" {
		t.Fatalf("journal_mode=%q err=%v", journal, err)
	}
	var fk int
	if err := db.WriteDB().QueryRow("PRAGMA foreign_keys").Scan(&fk); err != nil || fk != 1 {
		t.Fatalf("foreign_keys=%d err=%v", fk, err)
	}
	var sync int
	if err := db.WriteDB().QueryRow("PRAGMA synchronous").Scan(&sync); err != nil || sync != 2 {
		t.Fatalf("synchronous=%d err=%v", sync, err)
	}
	var busy int
	if err := db.WriteDB().QueryRow("PRAGMA busy_timeout").Scan(&busy); err != nil || busy != 5000 {
		t.Fatalf("busy_timeout=%d err=%v", busy, err)
	}
	if _, err := Open(Config{Dir: dir, DBName: "test"}); err == nil {
		t.Fatal("second instance lock accepted")
	} else if e, ok := domain.AsError(err); !ok || e.Code != domain.CodeFileLocked {
		t.Fatalf("second lock error: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := Open(Config{Dir: dir, DBName: "test"})
	if err != nil {
		t.Fatalf("reopen after close: %v", err)
	}
	_ = again.Close()
}

func TestMigrateReentrantAndUnknown(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	migrations := []Migration{
		{Version: 1, Name: "init", SQL: `CREATE TABLE items (id INTEGER PRIMARY KEY, v TEXT NOT NULL);`},
		{Version: 2, Name: "more", SQL: `CREATE TABLE logs (id INTEGER PRIMARY KEY, msg TEXT NOT NULL);`},
	}
	if err := Migrate(ctx, db, migrations); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, db, migrations); err != nil {
		t.Fatalf("reentrant migrate: %v", err)
	}
	if err := Migrate(ctx, db, migrations[:1]); err == nil {
		t.Fatal("downgrade migration accepted")
	} else if e, ok := domain.AsError(err); !ok || e.Code != domain.CodeUnknownMigration {
		t.Fatalf("unknown migration code: %v", err)
	}
	renamed := []Migration{migrations[0], {Version: 2, Name: "renamed", SQL: migrations[1].SQL}}
	if err := Migrate(ctx, db, renamed); err == nil {
		t.Fatal("renamed applied migration accepted")
	}
	// Schema is usable and rollback works.
	if err := db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO items(id, v) VALUES(1, 'a')`); err != nil {
			return err
		}
		return domain.Err(domain.CodeConflict)
	}); err == nil {
		t.Fatal("expected rollback error")
	}
	var count int
	if err := db.ReadDB().QueryRow(`SELECT COUNT(*) FROM items`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("rollback failed count=%d err=%v", count, err)
	}
}

func TestConcurrentWritesSerialize(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	if err := Migrate(ctx, db, []Migration{{Version: 1, Name: "init", SQL: `CREATE TABLE counter (id INTEGER PRIMARY KEY, n INTEGER NOT NULL); INSERT INTO counter(id, n) VALUES(1, 0);`}}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := db.WithWriteTx(ctx, func(tx *sql.Tx) error {
				if _, err := tx.ExecContext(ctx, `UPDATE counter SET n = n + 1 WHERE id = 1`); err != nil {
					return err
				}
				return nil
			})
			if err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	var n int
	if err := db.ReadDB().QueryRow(`SELECT n FROM counter WHERE id = 1`).Scan(&n); err != nil || n != 20 {
		t.Fatalf("counter=%d err=%v", n, err)
	}
	if err := db.WithReadTx(ctx, func(tx *sql.Tx) error {
		var v int
		if err := tx.QueryRow(`SELECT n FROM counter WHERE id = 1`).Scan(&v); err != nil {
			return err
		}
		if v != 20 {
			return fmt.Errorf("read tx saw %d", v)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
