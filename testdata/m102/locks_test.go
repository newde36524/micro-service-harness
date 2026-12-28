package demo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/go-sql-driver/mysql"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The probe runs after queue reconciliation, against separate InnoDB rows.
func TestLocks102(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	db, e := sql.Open("mysql", "probe:"+os.Getenv("H10_PW")+"@tcp("+os.Getenv("H10_DB")+")/h97?timeout=3s&readTimeout=12s")
	check(e)
	defer db.Close()
	_, e = db.ExecContext(ctx, "CREATE TABLE contention102(id INT PRIMARY KEY,v INT NOT NULL) ENGINE=InnoDB")
	check(e)
	_, e = db.ExecContext(ctx, "INSERT INTO contention102 VALUES(1,0),(2,0)")
	check(e)
	a, e := db.Conn(ctx)
	check(e)
	defer a.Close()
	b, e := db.Conn(ctx)
	check(e)
	defer b.Close()
	begin := func(c *sql.Conn) *sql.Tx { tx, e := c.BeginTx(ctx, nil); check(e); return tx }
	inc := func(tx *sql.Tx, id int) error {
		_, e := tx.ExecContext(ctx, "UPDATE contention102 SET v=v+1 WHERE id=?", id)
		return e
	}
	expect := func(err error, code uint16) {
		var me *mysql.MySQLError
		if !contended101(err) || !errors.As(err, &me) || me.Number != code {
			t.Fatalf("wanted %d, got %v", code, err)
		}
	}
	_, e = b.ExecContext(ctx, "SET SESSION innodb_lock_wait_timeout=1")
	check(e)
	x, y := begin(a), begin(b)
	check(inc(x, 1))
	check(inc(y, 2))
	start := time.Now()
	expect(inc(y, 1), 1205)
	waited := time.Since(start).Milliseconds()
	check(y.Rollback())
	check(x.Rollback())
	retry := func() { tx := begin(b); defer tx.Rollback(); check(inc(tx, 1)); check(inc(tx, 2)); check(tx.Commit()) }
	retry()
	_, e = b.ExecContext(ctx, "SET SESSION innodb_lock_wait_timeout=8")
	check(e)
	x, y = begin(a), begin(b)
	check(inc(x, 1))
	check(inc(y, 2))
	done := make(chan error, 1)
	go func() { done <- inc(x, 2) }()
	ey := inc(y, 1)
	ex := <-done
	if ex != nil {
		expect(ex, 1213)
		check(ey)
		x.Rollback()
		check(y.Commit())
	} else {
		expect(ey, 1213)
		y.Rollback()
		check(x.Commit())
	}
	retry()
	var n int
	check(db.QueryRowContext(ctx, "SELECT COUNT(*) FROM contention102 WHERE v=3").Scan(&n))
	if n != 2 {
		t.Fatal("rollback/retry imbalance")
	}
	data, e := json.Marshal(map[string]any{"timeout": 1205, "wait_ms": waited, "deadlock": 1213, "recovered": 2, "values": []int{3, 3}})
	check(e)
	check(os.WriteFile(filepath.Join(os.Getenv("H10_DIR"), "locks"), data, 0600))
}
