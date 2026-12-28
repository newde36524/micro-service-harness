package demo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

const chunk101 = 16

var fast102 = os.Getenv("H102_FAST") == "1"

// Only database-derived integers are rendered into SQL lists.
func ids101(jobs []job10) string {
	s := make([]string, len(jobs))
	for i, j := range jobs {
		s[i] = strconv.Itoa(j.id)
	}
	return strings.Join(s, ",")
}

func claim101(ctx context.Context, db *sql.DB, owner string) ([]job10, error) {
	tx, e := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	query := "SELECT id,token FROM q10 FORCE INDEX(ready) WHERE done=0 AND until_at<=NOW(6) ORDER BY until_at,id LIMIT ? FOR UPDATE SKIP LOCKED"
	var rows *sql.Rows
	if fast102 {
		// Prefer disjoint account sets. Steal remaining work if the preferred lane drains.
		rows, e = tx.QueryContext(ctx, "SELECT id,token FROM q10 FORCE INDEX(lanes) WHERE lane=? AND done=0 AND until_at<=NOW(6) ORDER BY until_at,id LIMIT 64 FOR UPDATE SKIP LOCKED", int(owner[len(owner)-1]-'0'))
	} else {
		rows, e = tx.QueryContext(ctx, query, chunk101)
	}
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var jobs []job10
	read := func() error {
		for rows.Next() {
			var j job10
			if e = rows.Scan(&j.id, &j.token); e != nil {
				return e
			}
			j.token++
			jobs = append(jobs, j)
		}
		return rows.Err()
	}
	if e = read(); e != nil {
		return nil, e
	}
	if fast102 && len(jobs) == 0 {
		rows, e = tx.QueryContext(ctx, query, chunk101)
		if e != nil {
			return nil, e
		}
		defer rows.Close()
		e = read()
	}
	if e != nil || len(jobs) == 0 {
		return nil, e
	}
	res, e := tx.ExecContext(ctx, "UPDATE q10 SET owner=?,token=token+1,until_at=TIMESTAMPADD(SECOND,30,NOW(6)) WHERE id IN ("+ids101(jobs)+")", owner)
	if e != nil {
		return nil, e
	}
	if n, e := res.RowsAffected(); e != nil || int(n) != len(jobs) {
		return nil, stale10
	}
	return jobs, tx.Commit()
}

// Stage acknowledgements inside the same transaction as the ledger and balances.
// Any invalid owner, token or lease rolls back the entire batch.
func apply101(ctx context.Context, db *sql.DB, owner string, jobs []job10) (int, error) {
	tx, e := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if e != nil {
		return 0, e
	}
	defer tx.Rollback()
	pairs := make([]string, len(jobs))
	for i, j := range jobs {
		pairs[i] = fmt.Sprintf("(%d,%d)", j.id, j.token)
	}
	res, e := tx.ExecContext(ctx, "UPDATE q10 SET done=1,acked=NOW(6) WHERE owner=? AND done=0 AND until_at>NOW(6) AND id IN ("+ids101(jobs)+") AND (id,token) IN ("+strings.Join(pairs, ",")+")", owner)
	if e != nil {
		return 0, e
	}
	n, e := res.RowsAffected()
	if e != nil {
		return 0, e
	}
	if int(n) != len(jobs) {
		return 0, stale10
	}
	// We own the queue rows exclusively. A conflicting ledger insert must fail closed.
	ids := ids101(jobs)
	rows, e := tx.QueryContext(ctx, "SELECT id,amount FROM ledger10 WHERE id IN ("+ids+")")
	if e != nil {
		return 0, e
	}
	defer rows.Close()
	seen := map[int]bool{}
	for rows.Next() {
		var id, amount int
		if e = rows.Scan(&id, &amount); e != nil {
			return 0, e
		}
		if amount != id {
			return 0, fmt.Errorf("conflicting replay %d", id)
		}
		seen[id] = true
	}
	if e = rows.Err(); e != nil {
		return 0, e
	}
	var values []string
	sums := map[int]int{}
	for _, j := range jobs {
		if seen[j.id] {
			continue
		}
		values = append(values, fmt.Sprintf("(%d,%d)", j.id, j.id))
		sums[j.id%64] += j.id
	}
	if len(values) > 0 {
		if _, e = tx.ExecContext(ctx, "INSERT INTO ledger10 VALUES"+strings.Join(values, ",")); e != nil {
			return 0, e
		}
		keys := make([]int, 0, len(sums))
		for k := range sums {
			keys = append(keys, k)
		}
		sort.Ints(keys)
		var cases, accounts []string
		for _, k := range keys {
			cases = append(cases, fmt.Sprintf("WHEN %d THEN %d", k, sums[k]))
			accounts = append(accounts, strconv.Itoa(k))
		}
		res, e = tx.ExecContext(ctx, "UPDATE accounts10 SET total=total+CASE id "+strings.Join(cases, " ")+" END WHERE id IN ("+strings.Join(accounts, ",")+") ORDER BY id")
		if e != nil {
			return 0, e
		}
		if n, e = res.RowsAffected(); e != nil || int(n) != len(keys) {
			return 0, errors.New("account mismatch")
		}
	}
	var expired int
	if e = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM q10 WHERE id IN ("+ids+") AND until_at<=NOW(6)").Scan(&expired); e != nil {
		return 0, e
	}
	if expired > 0 {
		return 0, stale10
	}
	return len(seen), tx.Commit()
}

type window101 struct{ limit, good, up, down int }

func (w *window101) observe(delay time.Duration, retries int) {
	if retries > 0 || delay > 100*time.Millisecond {
		w.good = 0
		if w.limit > 1 {
			w.limit = max(1, w.limit/2)
			w.down++
		}
	} else if delay < 50*time.Millisecond {
		w.good++
		if w.good >= 8 && w.limit < 4 {
			w.good = 0
			w.limit++
			w.up++
		}
	} else {
		w.good = 0
	}
}

type sample101 struct {
	size, dup, stale, retries int
	elapsed                   time.Duration
	err                       error
}

func contended101(e error) bool {
	var me *mysql.MySQLError
	return errors.As(e, &me) && (me.Number == 1213 || me.Number == 1205)
}

func work101(ctx context.Context, db *sql.DB, owner string, held, high *atomic.Int64) (s sample101) {
	start := time.Now()
	defer func() { s.elapsed = time.Since(start) }()
	var batch []job10
	for attempt := 0; ; attempt++ {
		batch, s.err = claim101(ctx, db, owner)
		if !contended101(s.err) || attempt >= 4 {
			break
		}
		s.retries++
		time.Sleep(time.Duration(1<<attempt) * 5 * time.Millisecond)
	}
	if s.err != nil || len(batch) == 0 {
		return
	}
	s.size = len(batch)
	n := held.Add(int64(s.size))
	defer held.Add(-int64(s.size))
	for h := high.Load(); h < n && !high.CompareAndSwap(h, n); h = high.Load() {
	}
	for i, j := range batch {
		if j.token != 2 {
			continue
		}
		bad := append([]job10(nil), batch...)
		bad[i].token--
		if _, err := apply101(ctx, db, owner, bad); !errors.Is(err, stale10) {
			s.err = fmt.Errorf("stale batch probe %d: %v", j.id, err)
			return
		}
		s.stale++
	}
	for attempt := 0; ; attempt++ {
		s.dup, s.err = apply101(ctx, db, owner, batch)
		if !contended101(s.err) || attempt >= 4 {
			return
		}
		s.retries++
		time.Sleep(time.Duration(1<<attempt) * 5 * time.Millisecond)
	}
}

// The scheduler reserves space before claiming. No claimed work waits in a channel.
func consume101(ctx context.Context, db *sql.DB, owner string, fed func() bool) (map[string]any, error) {
	var held, high atomic.Int64
	w := window101{limit: 2}
	results := make(chan sample101, 4)
	active, peak, completed, duplicates, stale, retries, batches, pauses := 0, 0, 0, 0, 0, 0, 0, 0
	var failure error
	idle := false
	for {
		for failure == nil && !idle && active < w.limit {
			active++
			go func() { results <- work101(ctx, db, owner, &held, &high) }()
		}
		if active == 0 {
			if failure != nil {
				return nil, failure
			}
			if fed() {
				var pending int
				if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM q10 WHERE done=0)").Scan(&pending); err != nil {
					return nil, err
				}
				if pending == 0 {
					break
				}
			}
			time.Sleep(60 * time.Millisecond)
			idle = false
			continue
		}
		if active >= w.limit {
			pauses++
		}
		s := <-results
		active--
		if s.err != nil {
			failure = s.err
			continue
		}
		if s.size == 0 {
			idle = true
			continue
		}
		w.observe(s.elapsed, s.retries)
		peak = max(peak, s.size)
		completed += s.size
		duplicates += s.dup
		stale += s.stale
		retries += s.retries
		batches++
	}
	return map[string]any{"completed": completed, "duplicates": duplicates, "stale_rejected": stale, "peak": high.Load(), "largest_batch": peak, "retries": retries, "batches": batches, "window_up": w.up, "window_down": w.down, "window_final": w.limit, "capacity_waits": pauses}, nil
}

func TestWindow101(t *testing.T) {
	w := window101{limit: 2}
	for i := 0; i < 40; i++ {
		w.observe(10*time.Millisecond, 0)
	}
	if w.limit != 4 || w.up != 2 {
		t.Fatal(w)
	}
	w.observe(200*time.Millisecond, 0)
	if w.limit != 2 {
		t.Fatal(w)
	}
	for i := 0; i < 10; i++ {
		w.observe(time.Millisecond, 1)
	}
	if w.limit != 1 || w.down != 2 {
		t.Fatal(w)
	}
	for i := 0; i < 8; i++ {
		w.observe(30*time.Millisecond, 0)
	}
	if w.limit != 2 {
		t.Fatal(w)
	}
}
