package demo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
	"github.com/redis/go-redis/v9"
)

func TestPartition103(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 55*time.Second)
	defer cancel()
	pw := os.Getenv("H103_PW")
	db, e := sql.Open("mysql", "probe:"+pw+"@tcp("+os.Getenv("H103_ADDR")+")/h97?timeout=1s&readTimeout=1s&writeTimeout=1s")
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	cache := redis.NewClient(&redis.Options{Addr: os.Getenv("H103_REDIS"), Password: pw, MaxRetries: -1, DialTimeout: time.Second, ReadTimeout: time.Second, WriteTimeout: time.Second, ContextTimeoutEnabled: true})
	defer cache.Close()
	const key = "partition103"
	const ttl = 8 * time.Second
	if os.Getenv("H103_ROLE") == "linux" {
		e = RunLeased(ctx, db, cache, key, ttl, func(child context.Context, token int64) error {
			if token != 1 {
				return fmt.Errorf("initial token %d", token)
			}
			fmt.Println("OWNER_READY")
			<-child.Done()
			if !errors.Is(context.Cause(child), ErrLeaseLost) {
				return errors.New("unexpected cancellation")
			}
			if db.PingContext(ctx) == nil || cache.Ping(ctx).Err() == nil {
				return errors.New("authority reachable during isolation")
			}
			fmt.Println("ISOLATED_CANCELLED")
			// Simulate work ignoring cancellation and writing after it reconnects.
			for ctx.Err() == nil {
				if db.PingContext(ctx) == nil && cache.Ping(ctx).Err() == nil {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
			var newer int64
			if err := db.QueryRowContext(ctx, "SELECT token FROM lease_jobs WHERE job_key=? AND valid_until>NOW(6)", key).Scan(&newer); err != nil {
				return err
			}
			if newer != 2 {
				return fmt.Errorf("unexpected new token %d", newer)
			}
			if err := WriteFenced(ctx, db, key, token, 999); !errors.Is(err, ErrLeaseLost) {
				return fmt.Errorf("stale write: %v", err)
			}
			fmt.Println("STALE_REJECTED")
			return nil
		})
		if !errors.Is(e, ErrLeaseLost) {
			t.Fatalf("expected loss: %v", e)
		}
		return
	}
	// Independent host process has no death proof. Both gates must expire.
	var remaining int64
	e = db.QueryRowContext(ctx, "SELECT TIMESTAMPDIFF(MICROSECOND,NOW(6),valid_until) FROM lease_jobs WHERE job_key=? AND token=1", key).Scan(&remaining)
	if e != nil || remaining <= 0 {
		t.Fatalf("missing live lease %v %d", e, remaining)
	}
	res, e := db.ExecContext(ctx, "UPDATE lease_jobs SET token=token+1 WHERE job_key=? AND valid_until<=NOW(6)", key)
	if e != nil {
		t.Fatal(e)
	}
	n, e := res.RowsAffected()
	if e != nil || n != 0 {
		t.Fatal("premature SQL takeover")
	}
	attempts := 0
	for ctx.Err() == nil {
		entered := false
		e = RunLeased(ctx, db, cache, key, ttl, func(work context.Context, token int64) error {
			entered = true
			if token != 2 || attempts == 0 {
				return fmt.Errorf("premature takeover %d", token)
			}
			if err := WriteFenced(work, db, key, token, 17); err != nil {
				return err
			}
			fmt.Printf("TAKEN %d %d\n", attempts, remaining)
			for work.Err() == nil {
				if _, err := os.Stat(os.Getenv("H103_RELEASE")); err == nil {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
			if cache.Get(work, key).Val() != "2" {
				return errors.New("successor lock lost")
			}
			return WriteFenced(work, db, key, token, 18)
		})
		if entered {
			if e != nil {
				t.Fatal(e)
			}
			return
		}
		if !errors.Is(e, ErrLeaseLost) {
			t.Fatal(e)
		}
		attempts++
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal(ctx.Err())
}
