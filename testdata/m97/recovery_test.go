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

func TestRecovery97(t *testing.T) {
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
		db, err := sql.Open("mysql", "probe:"+secret+"@tcp("+os.Getenv("H96_M"+i)+")/h97?timeout=4s&readTimeout=8s&writeTimeout=8s")
		check(err)
		addr := os.Getenv("H96_R" + i)
		r := redis.NewClient(&redis.Options{Addr: addr, Password: secret, MaxRetries: -1, DialTimeout: time.Second})
		t.Cleanup(func() { db.Close(); r.Close() })
		return db, r, asynq.RedisClientOpt{Addr: addr, Password: secret}
	}
	next, cache, broker := open("2")
	sender := asynq.NewClient(broker)
	defer sender.Close()
	const old = 1
	const ttl = 1500 * time.Millisecond
	var event string
	var amount int
	check(next.QueryRow("SELECT id,result FROM outbox JOIN lease_jobs ON job_key='order' WHERE sent=0").Scan(&event, &amount))
	if event != "event17" || amount != 17 {
		t.Fatal("lost SQL source")
	}
	task := asynq.NewTask("credit", []byte(event))
	check(RunLeased(ctx, next, cache, "order", ttl, func(work context.Context, token int64) error {
		if token <= old || !errors.Is(WriteFenced(work, next, "order", old, 99), ErrLeaseLost) {
			t.Fatal("stale owner")
		}
		if e := cache.Get(work, "delivery:"+event).Err(); !errors.Is(e, redis.Nil) {
			t.Fatal("expected lost marker")
		}
		check(cache.Set(work, "delivery:"+event, amount, 0).Err())
		_, e := sender.EnqueueContext(work, task, asynq.TaskID(event), asynq.Retention(time.Minute))
		check(e)
		res, e := next.ExecContext(work, "UPDATE outbox JOIN lease_jobs ON job_key='order' SET sent=1 WHERE id=? AND token=? AND valid_until>NOW(6)", event, token)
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
			if _, e = tx.ExecContext(ctx, "UPDATE balance SET amount=amount+? WHERE id=1", amount); e != nil {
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
	until := time.Now().Add(10 * time.Second)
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
	var receipts, sent int
	check(next.QueryRow("SELECT (SELECT COUNT(*) FROM receipts),amount,(SELECT sent FROM outbox WHERE id='event17') FROM balance").Scan(&receipts, &amount, &sent))
	if receipts != 1 || amount != 17 || sent != 1 || count.Load() != 2 {
		t.Fatal("inconsistent result")
	}
	signal("verified", `{"reconstructed":true,"stale_rejected":true,"deliveries":2,"receipts":1,"amount":17,"pending":0}`)
}
