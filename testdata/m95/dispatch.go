package demo

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

var ErrLeaseLost = errors.New("lease lost")

// WriteFenced gates the side effect at the database, even for a detached caller.
func WriteFenced(ctx context.Context, db *sql.DB, key string, token, value int64) error {
	res, err := db.ExecContext(ctx, "UPDATE lease_jobs SET result=? WHERE job_key=? AND token=? AND valid_until>NOW(6)", value, key, token)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrLeaseLost
	}
	return nil
}

const extendLease = "if redis.call('get',KEYS[1])==ARGV[1] then return redis.call('pexpire',KEYS[1],ARGV[2]) else return 0 end"
const dropLease = "if redis.call('get',KEYS[1])==ARGV[1] then return redis.call('del',KEYS[1]) else return 0 end"

// RunLeased uses the durable row as the authority. Redis is an additional gate.
func RunLeased(ctx context.Context, db *sql.DB, r *redis.Client, key string, ttl time.Duration, work func(context.Context, int64) error) error {
	if ttl < 100*time.Millisecond {
		return ErrLeaseLost
	}
	res, err := db.ExecContext(ctx, "UPDATE lease_jobs SET token=LAST_INSERT_ID(token+1),valid_until=TIMESTAMPADD(MICROSECOND,?,NOW(6)) WHERE job_key=? AND valid_until<=NOW(6)", ttl.Microseconds(), key)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrLeaseLost
	}
	token, err := res.LastInsertId()
	if err != nil {
		return err
	}
	owner := strconv.FormatInt(token, 10)
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), time.Second)
		defer done()
		db.ExecContext(cleanup, "UPDATE lease_jobs SET valid_until=NOW(6) WHERE job_key=? AND token=?", key, token)
		r.Eval(cleanup, dropLease, []string{key}, owner)
	}()
	ok, err := r.SetNX(ctx, key, owner, ttl).Result()
	if err != nil {
		return err
	}
	if !ok {
		return ErrLeaseLost
	}
	child, cancel := context.WithCancelCause(ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		tick := time.NewTicker(ttl / 4)
		defer tick.Stop()
		for {
			select {
			case <-child.Done():
				return
			case <-tick.C:
				op, end := context.WithTimeout(child, ttl/4)
				renewed, err := r.Eval(op, extendLease, []string{key}, owner, ttl.Milliseconds()).Int()
				if err == nil && renewed == 1 {
					update, e := db.ExecContext(op, "UPDATE lease_jobs SET valid_until=TIMESTAMPADD(MICROSECOND,?,NOW(6)) WHERE job_key=? AND token=? AND valid_until>NOW(6)", ttl.Microseconds(), key, token)
					if e == nil {
						if count, e := update.RowsAffected(); e == nil && count == 1 {
							end()
							continue
						}
					}
				}
				end()
				// Close the storage gate before notifying work that ignores cancellation.
				revoke, finish := context.WithTimeout(context.Background(), ttl/4)
				_, _ = db.ExecContext(revoke, "UPDATE lease_jobs SET valid_until=NOW(6) WHERE job_key=? AND token=?", key, token)
				finish()
				cancel(ErrLeaseLost)
				return
			}
		}
	}()
	defer func() { cancel(nil); <-stopped }()
	err = work(child, token)
	if cause := context.Cause(child); cause != nil {
		return cause
	}
	return err
}
