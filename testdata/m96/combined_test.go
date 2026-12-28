package demo

import (
	"context"
	"database/sql"
	"errors"
	_ "github.com/go-sql-driver/mysql"
	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestCombined96(t *testing.T) {
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	secret := os.Getenv("H96_PASSWORD")
	file := func(name string) string { return filepath.Join(os.Getenv("H96_DIR"), name) }
	signal := func(name, body string) { check(os.WriteFile(file(name), []byte(body), 0600)) }
	open := func(i string) (*sql.DB, *redis.Client, asynq.RedisClientOpt) {
		db, err := sql.Open("mysql", "probe:"+secret+"@tcp("+os.Getenv("H96_M"+i)+")/h96?timeout=1s&readTimeout=2s&writeTimeout=2s")
		check(err)
		addr := os.Getenv("H96_R" + i)
		r := redis.NewClient(&redis.Options{Addr: addr, Password: secret, MaxRetries: -1, DialTimeout: time.Second})
		t.Cleanup(func() { db.Close(); r.Close() })
		return db, r, asynq.RedisClientOpt{Addr: addr, Password: secret}
	}
	db, r, opt := open("1")
	for _, q := range []string{
		"CREATE TABLE lease_jobs(job_key VARCHAR(96) PRIMARY KEY,token BIGINT NOT NULL,valid_until DATETIME(6) NOT NULL,result BIGINT NOT NULL)",
		"INSERT INTO lease_jobs VALUES('order',0,NOW(6),0)",
		"CREATE TABLE outbox(id VARCHAR(64) PRIMARY KEY,sent INT NOT NULL)",
		"CREATE TABLE receipts(id VARCHAR(64) PRIMARY KEY)",
		"CREATE TABLE balance(id INT PRIMARY KEY,amount INT NOT NULL)",
		"INSERT INTO balance VALUES(1,0)",
	} {
		_, err := db.Exec(q)
		check(err)
	}
	c := asynq.NewClient(opt)
	defer c.Close()
	task := asynq.NewTask("credit", []byte("event17"))
	const ttl = 1500 * time.Millisecond
	var old int64
	err := RunLeased(ctx, db, r, "order", ttl, func(work context.Context, token int64) error {
		old = token
		time.Sleep(3 * ttl)
		if work.Err() != nil {
			t.Fatal("lost before fault")
		}
		tx, e := db.BeginTx(work, nil)
		check(e)
		defer tx.Rollback()
		res, e := tx.ExecContext(work, "UPDATE lease_jobs SET result=17 WHERE job_key='order' AND token=? AND valid_until>NOW(6)", token)
		check(e)
		n, e := res.RowsAffected()
		check(e)
		if n != 1 {
			t.Fatal("initial fence")
		}
		_, e = tx.ExecContext(work, "INSERT INTO outbox VALUES('event17',0)")
		check(e)
		check(tx.Commit())
		_, e = c.EnqueueContext(work, task, asynq.TaskID("event17"), asynq.Retention(time.Minute))
		check(e)
		signal("committed", "")
		select {
		case <-work.Done():
		case <-time.After(20 * time.Second):
			t.Fatal("lease not cancelled")
		}
		return work.Err()
	})
	if !errors.Is(err, ErrLeaseLost) {
		t.Fatal("missing loss", err)
	}
	until := time.Now().Add(12 * time.Second)
	for db.PingContext(ctx) == nil || r.Ping(ctx).Err() == nil {
		if time.Now().After(until) {
			t.Fatal("both dependencies must be down")
		}
		time.Sleep(100 * time.Millisecond)
	}
	signal("cancelled", "")
	for {
		if _, e := os.Stat(file("promoted")); e == nil {
			break
		}
		if time.Now().After(until) {
			t.Fatal("promotion timeout")
		}
		time.Sleep(100 * time.Millisecond)
	}
	next, cache, broker := open("2")
	sender := asynq.NewClient(broker)
	defer sender.Close()
	time.Sleep(ttl + 300*time.Millisecond)
	check(RunLeased(ctx, next, cache, "order", ttl, func(work context.Context, token int64) error {
		if token <= old || !errors.Is(WriteFenced(work, next, "order", old, 99), ErrLeaseLost) {
			t.Fatal("stale write")
		}
		var sent, result int
		check(next.QueryRow("SELECT sent,result FROM outbox JOIN lease_jobs ON job_key='order' WHERE id='event17'").Scan(&sent, &result))
		if sent != 0 || result != 17 {
			t.Fatal("lost durable intent")
		}
		_, e := sender.EnqueueContext(work, task, asynq.TaskID("event17"))
		if !errors.Is(e, asynq.ErrTaskIDConflict) {
			t.Fatal("queued task lost")
		}
		res, e := next.ExecContext(work, "UPDATE outbox JOIN lease_jobs ON job_key='order' SET sent=1 WHERE id='event17' AND token=? AND valid_until>NOW(6)", token)
		check(e)
		n, e := res.RowsAffected()
		check(e)
		if n != 1 {
			t.Fatal("confirmation")
		}
		return nil
	}))
	dup, e := sender.Enqueue(task, asynq.Retention(time.Minute))
	check(e)
	var count atomic.Int32
	w := asynq.NewServer(broker, asynq.Config{Concurrency: 2, TaskCheckInterval: 50 * time.Millisecond})
	check(w.Start(asynq.HandlerFunc(func(ctx context.Context, t *asynq.Task) error {
		tx, e := next.BeginTx(ctx, nil)
		if e != nil {
			return e
		}
		defer tx.Rollback()
		res, e := tx.ExecContext(ctx, "INSERT INTO receipts VALUES(?) ON DUPLICATE KEY UPDATE id=id", string(t.Payload()))
		if e != nil {
			return e
		}
		n, e := res.RowsAffected()
		if e != nil {
			return e
		}
		if n == 1 {
			if _, e = tx.ExecContext(ctx, "UPDATE balance SET amount=amount+17 WHERE id=1"); e != nil {
				return e
			}
		}
		if e = tx.Commit(); e == nil {
			count.Add(1)
		}
		return e
	})))
	defer w.Shutdown()
	inspect := asynq.NewInspector(broker)
	defer inspect.Close()
	until = time.Now().Add(10 * time.Second)
	for _, id := range []string{"event17", dup.ID} {
		for {
			info, e := inspect.GetTaskInfo("default", id)
			check(e)
			if info.State == asynq.TaskStateCompleted {
				break
			}
			if time.Now().After(until) {
				t.Fatal("consumer timeout")
			}
			time.Sleep(40 * time.Millisecond)
		}
	}
	var receipts, amount, sent int
	check(next.QueryRow("SELECT (SELECT COUNT(*) FROM receipts),amount,(SELECT sent FROM outbox WHERE id='event17') FROM balance").Scan(&receipts, &amount, &sent))
	if receipts != 1 || amount != 17 || sent != 1 || count.Load() != 2 {
		t.Fatal("inconsistent result")
	}
	signal("verified", `{"both_down":true,"stale_rejected":true,"deliveries":2,"receipts":1,"amount":17,"pending":0}`)
}
