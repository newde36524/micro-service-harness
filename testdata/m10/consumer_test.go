package demo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/go-sql-driver/mysql"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type job10 struct{ id, token int }

func claim10(ctx context.Context, db *sql.DB, owner string, ttl int) (job10, error) {
	var j job10
	tx, e := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if e != nil {
		return j, e
	}
	defer tx.Rollback()
	e = tx.QueryRowContext(ctx, "SELECT id,token FROM q10 FORCE INDEX(ready) WHERE done=0 AND until_at<=NOW(6) ORDER BY until_at,id LIMIT 1 FOR UPDATE SKIP LOCKED").Scan(&j.id, &j.token)
	if e != nil {
		return j, e
	}
	j.token++
	_, e = tx.ExecContext(ctx, "UPDATE q10 SET token=?,owner=?,until_at=TIMESTAMPADD(SECOND,?,NOW(6)) WHERE id=?", j.token, owner, ttl, j.id)
	if e != nil {
		return j, e
	}
	return j, tx.Commit()
}

var stale10 = errors.New("stale claim")

func apply10(ctx context.Context, db *sql.DB, owner string, j job10, ack bool) (bool, error) {
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		return false, e
	}
	defer tx.Rollback()
	var id int
	e = tx.QueryRowContext(ctx, "SELECT id FROM q10 WHERE id=? AND token=? AND owner=? AND done=0 AND until_at>NOW(6) FOR UPDATE", j.id, j.token, owner).Scan(&id)
	if e == sql.ErrNoRows {
		return false, stale10
	}
	if e != nil {
		return false, e
	}
	res, e := tx.ExecContext(ctx, "INSERT INTO ledger10 VALUES(?,?) ON DUPLICATE KEY UPDATE id=id", id, id)
	if e != nil {
		return false, e
	}
	n, e := res.RowsAffected()
	if e != nil {
		return false, e
	}
	if n == 1 {
		_, e = tx.ExecContext(ctx, "UPDATE accounts10 SET total=total+? WHERE id=?", id, id%64)
		if e != nil {
			return false, e
		}
	}
	if ack {
		res, e = tx.ExecContext(ctx, "UPDATE q10 SET done=1,acked=NOW(6) WHERE id=? AND until_at>NOW(6)", id)
		if e != nil {
			return false, e
		}
		affected, e := res.RowsAffected()
		if e != nil {
			return false, e
		}
		if affected != 1 {
			return false, stale10
		}
	}
	return n == 0, tx.Commit()
}

func TestMulti10(t *testing.T) {
	soak, _ := strconv.Atoi(os.Getenv("H102_SECONDS"))
	ctx, cancel := context.WithTimeout(t.Context(), time.Duration(260+soak)*time.Second)
	defer cancel()
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	role := os.Getenv("H10_ROLE")
	file := func(name string) string { return filepath.Join(os.Getenv("H10_DIR"), name) }
	write := func(name string, v any) { b, e := json.Marshal(v); check(e); check(os.WriteFile(file(name), b, 0600)) }
	db, e := sql.Open("mysql", "probe:"+os.Getenv("H10_PW")+"@tcp("+os.Getenv("H10_DB")+")/h97?timeout=3s&readTimeout=12s&writeTimeout=5s&interpolateParams=true")
	check(e)
	defer db.Close()
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(8)
	exec := func(q string) { _, e := db.ExecContext(ctx, q); check(e) }
	count := 5120
	if s := os.Getenv("H10_REQUESTS"); s != "" {
		count, e = strconv.Atoi(s)
		check(e)
		if count < 1024 || count > 50000 {
			t.Fatal("H10_REQUESTS outside 1024..50000")
		}
	}
	initial := count * 4 / 5
	feed := func(first, last int) {
		for i := first; i <= last; i += 128 {
			values := []string{}
			for j := i; j <= last && j < i+128; j++ {
				values = append(values, fmt.Sprintf("(%d)", j))
			}
			exec("INSERT INTO q10(id) VALUES" + strings.Join(values, ","))
			if first > 1 {
				time.Sleep(60 * time.Millisecond)
			}
		}
	}
	if role == "seed" {
		exec("CREATE TABLE q10(id INT PRIMARY KEY,owner VARCHAR(16),token INT DEFAULT 0,done INT DEFAULT 0,created DATETIME(6) DEFAULT CURRENT_TIMESTAMP(6),acked DATETIME(6),until_at DATETIME(6) DEFAULT '2001-01-01', INDEX ready(done,until_at,id))")
		if fast102 {
			exec("ALTER TABLE q10 ADD lane INT GENERATED ALWAYS AS (MOD(id,4)) STORED, ADD INDEX lanes(lane,done,until_at,id)")
		}
		exec("CREATE TABLE ledger10(id INT PRIMARY KEY,amount INT NOT NULL)")
		exec("CREATE TABLE accounts10(id INT PRIMARY KEY,total BIGINT NOT NULL)")
		for i := 0; i < 64; i++ {
			exec(fmt.Sprintf("INSERT INTO accounts10 VALUES(%d,0)", i))
		}
		feed(1, initial)
		write("initial", initial)
		write("count", count)
		return
	}
	if strings.HasPrefix(role, "old") {
		j, e := claim10(ctx, db, role, 5)
		check(e)
		_, e = apply10(ctx, db, role, j, false)
		check(e)
		_, e = claim10(ctx, db, role, 5)
		check(e)
		write(role, true)
		<-ctx.Done()
		t.Fatal("not killed")
	}
	check(db.PingContext(ctx))
	write(role, true)
	for {
		if _, e := os.Stat(file("go")); e == nil {
			break
		}
		check(ctx.Err())
		time.Sleep(10 * time.Millisecond)
	}
	if role == "producer" {
		// Release live traffic only once a replacement has acknowledged work.
		for {
			var ready int
			check(db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM q10 WHERE done=1)").Scan(&ready))
			if ready == 1 {
				break
			}
			time.Sleep(30 * time.Millisecond)
		}
		feed(initial+1, count)
		if soak > 0 {
			deadline := time.Now().Add(time.Duration(soak) * time.Second)
			for time.Now().Before(deadline) {
				feed(count+1, count+128)
				count += 128
			}
			write("count", count)
		}
		write("fed", true)
		return
	}
	var stats map[string]any
	if os.Getenv("H10_BATCH") == "1" {
		stats, e = consume101(ctx, db, role, func() bool { _, err := os.Stat(file("fed")); return err == nil })
		check(e)
	} else {
		var staleRejected int
		var wg sync.WaitGroup
		var mu sync.Mutex
		completed, duplicates, retries, active, peak := 0, 0, 0, 0, 0
		for i := 0; i < 64; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for ctx.Err() == nil {
					j, e := claim10(ctx, db, role, 30)
					if e == sql.ErrNoRows {
						time.Sleep(150 * time.Millisecond)
						if _, e := os.Stat(file("fed")); e == nil {
							var n int
							if e = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM q10 WHERE done=0").Scan(&n); e != nil {
								t.Error(e)
								cancel()
								return
							}
							if n == 0 {
								return
							}
						}
						continue
					}
					var me *mysql.MySQLError
					if errors.As(e, &me) && me.Number == 1213 {
						mu.Lock()
						retries++
						mu.Unlock()
						continue
					}
					if e != nil {
						t.Error(e)
						cancel()
						return
					}
					mu.Lock()
					active++
					peak = max(peak, active)
					mu.Unlock()
					// Hold owner constant so a missing generation check cannot hide behind owner matching.
					if j.token == 2 {
						old := j
						old.token--
						if _, err := apply10(ctx, db, role, old, true); !errors.Is(err, stale10) {
							t.Errorf("old token for %d not rejected: %v", j.id, err)
							cancel()
							return
						}
						mu.Lock()
						staleRejected++
						mu.Unlock()
					}
					dup, e := apply10(ctx, db, role, j, true)
					if e != nil {
						t.Error(e)
						cancel()
						return
					}
					mu.Lock()
					active--
					completed++
					if dup {
						duplicates++
					}
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		check(ctx.Err())
		stats = map[string]any{"completed": completed, "duplicates": duplicates, "peak": peak, "retries": retries, "stale_rejected": staleRejected}
	}
	fields := "TIMESTAMPDIFF(MICROSECOND,created,acked)"
	if soak > 0 {
		fields += ",TIMESTAMPDIFF(MICROSECOND,'2000-01-01',acked)"
	}
	rows, e := db.QueryContext(ctx, "SELECT "+fields+" FROM q10 WHERE owner=? AND done=1", role)
	check(e)
	defer rows.Close()
	var samples, stamps []int64
	for rows.Next() {
		var us int64
		if soak > 0 {
			var stamp int64
			check(rows.Scan(&us, &stamp))
			stamps = append(stamps, stamp)
		} else {
			check(rows.Scan(&us))
		}
		samples = append(samples, us)
	}
	check(rows.Err())
	if soak > 0 {
		stats["ack_us"] = stamps
	}
	stats["latency_us"] = samples
	write("stats"+role[3:], stats)
}
