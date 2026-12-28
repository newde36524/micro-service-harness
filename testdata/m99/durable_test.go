package demo

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

// IDs 1..40 are already committed by the continuity drill.
func TestDurable99(t *testing.T) {
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	dir := os.Getenv("H99_DIR")
	signal := func(key string) { check(os.WriteFile(filepath.Join(dir, key), []byte("1"), 0600)) }
	var switched atomic.Bool
	var primary, backup, failed atomic.Int64
	mysql.RegisterDialContext("pair99", func(ctx context.Context, _ string) (net.Conn, error) {

		if !switched.Load() {
			c, err := dial99(ctx, os.Getenv("H99_A"))
			if err == nil {
				primary.Add(1)
				return c, nil
			}
			failed.Add(1)
		}
		c, err := dial99(ctx, os.Getenv("H99_B"))
		if err == nil {
			backup.Add(1)
			switched.Store(true)
		}
		return c, err
	})
	defer mysql.DeregisterDialContext("pair99")
	db, e := sql.Open("mysql", "probe:"+os.Getenv("H99_PW")+"@pair99(router)/h97?readTimeout=3s&writeTimeout=3s")
	check(e)
	defer db.Close()
	db.SetMaxOpenConns(20)
	db.SetMaxIdleConns(20)
	accept := func(first, last int) error {
		tx, e := db.BeginTx(ctx, nil)
		if e != nil {
			return e
		}
		defer tx.Rollback()
		for id := first; id <= last; id++ {
			if _, e = tx.ExecContext(ctx, "INSERT INTO inbox99 VALUES(?,?,0) ON DUPLICATE KEY UPDATE id=id", id, id); e != nil {
				return e
			}
		}
		return tx.Commit()
	}
	ack := func(id int) error {
		_, e := db.ExecContext(ctx, "UPDATE inbox99 SET done=1 WHERE id=?", id)
		return e
	}
	if os.Getenv("H99_PHASE") == "seed" {
		_, e = db.ExecContext(ctx, "CREATE TABLE inbox99(id INT PRIMARY KEY,amount INT NOT NULL,done INT NOT NULL)")
		check(e)
		check(accept(41, 552))
		for id := 41; id <= 72; id++ {
			_, _, e := credit98(ctx, db, id, id)
			check(e)
			if id != 72 {
				check(ack(id))
			}
		}
		if backup.Load() != 0 {
			t.Fatal("primary unavailable before crash")
		}
		signal("crash")
		<-ctx.Done()
		t.Fatal("missing crash")
	}
	type request struct{ id, amount int }
	pending := func() []request {
		rows, e := db.QueryContext(ctx, "SELECT id,amount FROM inbox99 WHERE done=0 ORDER BY id")
		check(e)
		defer rows.Close()
		var batch []request
		for rows.Next() {
			var r request
			check(rows.Scan(&r.id, &r.amount))
			batch = append(batch, r)
		}
		check(rows.Err())
		return batch
	}
	batch := pending()
	if len(batch) != 481 || batch[0].id != 72 {
		t.Fatal("bad crash snapshot")
	}
	var retries, duplicates, active, peak atomic.Int64
	// Serialize only the observation of completed acknowledgements.
	var observed sync.Mutex
	var last time.Time
	var longest time.Duration
	observe := func() {
		observed.Lock()
		defer observed.Unlock()
		now := time.Now()
		if !last.IsZero() {
			longest = max(longest, now.Sub(last))
		}
		last = now
	}
	retry := func(fn func() error) error {
		for attempt := 0; ; attempt++ {
			e := fn()
			if e == nil {
				return nil
			}
			if attempt >= 20 || ctx.Err() != nil {
				return e
			}
			retries.Add(1)
			time.Sleep(time.Duration(min(10, attempt+1)) * 50 * time.Millisecond)
		}
	}
	drain := func(batch []request, first bool) {
		jobs := make(chan request, len(batch))
		for _, r := range batch {
			jobs <- r
		}
		close(jobs)
		var wg sync.WaitGroup
		for i := 0; i < 32; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for r := range jobs {
					n := active.Add(1)
					for old := peak.Load(); old < n && !peak.CompareAndSwap(old, n); old = peak.Load() {
					}
					if e := retry(func() error {
						_, dup, e := credit98(ctx, db, r.id, r.amount)
						if e != nil {
							return e
						}
						if dup {
							duplicates.Add(1)
						}
						return ack(r.id)
					}); e != nil {
						t.Error(e)
						return
					}
					observe()
					active.Add(-1)
					if first {
						time.Sleep(40 * time.Millisecond)
					}
				}
			}()
		}
		wg.Wait()
		if t.Failed() {
			t.FailNow()
		}
	}
	start := time.Now()
	drain(batch, true)
	if primary.Load() == 0 || backup.Load() == 0 || failed.Load() == 0 || peak.Load() < 16 || duplicates.Load() < 1 {
		t.Fatalf("route or replay missing A=%d B=%d failures=%d peak=%d duplicates=%d", primary.Load(), backup.Load(), failed.Load(), peak.Load(), duplicates.Load())
	}
	check(retry(func() error { return accept(553, 680) }))
	more := pending()
	if len(more) != 128 {
		t.Fatal("new traffic")
	}
	// Concurrent redelivery of the same 32 keys exercises the unique index.
	mixed := make([]request, 0, 160)
	for i, r := range more {
		mixed = append(mixed, r)
		if i < 32 {
			mixed = append(mixed, r)
		}
	}
	drain(mixed, false)
	if duplicates.Load() < 33 {
		t.Fatal("missing duplicate receipts")
	}
	if len(pending()) != 0 {
		t.Fatal("undrained")
	}
	result, e := json.Marshal(map[string]any{
		"initial": 512, "pending_on_restart": len(batch), "new_on_backup": len(more),
		"peak_inflight": peak.Load(), "duplicates": duplicates.Load(), "retries": retries.Load(),
		"a_connections": primary.Load(), "a_dial_errors": failed.Load(), "b_connections": backup.Load(),
		"elapsed_ms": time.Since(start).Milliseconds(), "max_ack_gap_ms": longest.Milliseconds(),
		"forced_redeliveries": len(mixed) - len(more),
	})
	check(e)
	check(os.WriteFile(filepath.Join(dir, "result"), result, 0600))
	fmt.Println(string(result))
}

// Test the local Router readiness check without a database.
func TestGreeting99(t *testing.T) {
	for _, payload := range []string{"", "\x01\x00\x00\x00\xff", "\x01\x00\x00\x00\x0a"} {
		listener, e := net.Listen("tcp", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		go func() {
			c, e := listener.Accept()
			if e == nil {
				_, _ = c.Write([]byte(payload))
				c.Close()
			}
		}()
		c, e := dial99(t.Context(), listener.Addr().String())
		listener.Close()
		if e != nil {
			if len(payload) > 4 && payload[4] == 10 {
				t.Fatal(e)
			}
			continue
		}
		got, err := io.ReadAll(c)
		c.Close()
		if err != nil || string(got) != payload || len(payload) < 5 || payload[4] != 10 {
			t.Fatalf("unexpected greeting %x %v", got, err)
		}
	}
}
