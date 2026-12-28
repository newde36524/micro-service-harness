package demo

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/redis/go-redis/v9"
)

// Keep the greeting buffered for the actual MySQL driver. A published
// container port can accept TCP even after the Router process exits.
type greeting99 struct {
	net.Conn
	reader *bufio.Reader
}

func (c *greeting99) Read(p []byte) (int, error) { return c.reader.Read(p) }

func dial99(ctx context.Context, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: time.Second}
	c, e := d.DialContext(ctx, "tcp", addr)
	if e != nil {
		return nil, e
	}
	if e = c.SetReadDeadline(time.Now().Add(2 * time.Second)); e != nil {
		c.Close()
		return nil, e
	}
	reader := bufio.NewReader(c)
	header, e := reader.Peek(5)
	if e != nil {
		c.Close()
		return nil, e
	}
	if header[3] != 0 || header[4] != 10 {
		c.Close()
		return nil, fmt.Errorf("missing MySQL protocol 10 greeting")
	}
	if e = c.SetReadDeadline(time.Time{}); e != nil {
		c.Close()
		return nil, e
	}
	return &greeting99{Conn: c, reader: reader}, nil
}

// The driver sees EOF instead of the server's successful COMMIT response.
type lostReply98 struct {
	net.Conn
	armed, lost *atomic.Bool
	drop        bool
}

func (c *lostReply98) Write(b []byte) (int, error) {
	if len(b) == 11 && b[4] == 3 && strings.EqualFold(string(b[5:]), "commit") && c.armed.CompareAndSwap(true, false) {
		c.drop = true
	}
	return c.Conn.Write(b)
}
func (c *lostReply98) Read(b []byte) (int, error) {
	n, e := c.Conn.Read(b)
	if c.drop && n >= 5 && b[4] == 0 {
		c.lost.Store(true)
		c.Conn.Close()
		return 0, io.EOF
	}
	return n, e
}

var errConflict98 = errors.New("same request id with different amount")

func credit98(ctx context.Context, db *sql.DB, id, amount int) (int, bool, error) {
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		return 0, false, e
	}
	defer tx.Rollback()
	var server int
	if e = tx.QueryRowContext(ctx, "SELECT @@server_id").Scan(&server); e != nil {
		return 0, false, e
	}
	res, e := tx.ExecContext(ctx, "INSERT INTO requests98 VALUES(?,?) ON DUPLICATE KEY UPDATE id=id", id, amount)
	if e != nil {
		return server, false, e
	}
	n, e := res.RowsAffected()
	if e != nil {
		return server, false, e
	}
	if n == 1 {
		_, e = tx.ExecContext(ctx, "UPDATE account98 SET total=total+? WHERE id=1", amount)
	} else {
		var prior int
		e = tx.QueryRowContext(ctx, "SELECT amount FROM requests98 WHERE id=?", id).Scan(&prior)
		if e == nil && prior != amount {
			return server, false, errConflict98
		}
	}
	if e != nil {
		return server, false, e
	}
	return server, n == 0, tx.Commit()
}

func TestContinuity98(t *testing.T) {
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	var armed, lost atomic.Bool
	dial := net.Dialer{Timeout: time.Second}
	mysql.RegisterDialContext("router98", func(ctx context.Context, addr string) (net.Conn, error) {
		var conn net.Conn
		var e error
		if backup := os.Getenv("H98_BACKUP"); backup != "" {
			conn, e = dial99(ctx, addr)
			if e != nil {
				conn, e = dial99(ctx, backup)
			}
		} else {
			conn, e = dial.DialContext(ctx, "tcp", addr)
		}
		if e != nil {
			return nil, e
		}
		return &lostReply98{Conn: conn, armed: &armed, lost: &lost}, nil
	})
	defer mysql.DeregisterDialContext("router98")
	pw := os.Getenv("H98_PW")
	db, e := sql.Open("mysql", "probe:"+pw+"@router98("+os.Getenv("H98_ROUTER")+")/h97?readTimeout=2s&writeTimeout=2s")
	check(e)
	defer db.Close()
	var mapping map[string]string
	check(json.Unmarshal([]byte(os.Getenv("H98_MAP")), &mapping))
	client := redis.NewFailoverClient(&redis.FailoverOptions{MasterName: "events", SentinelAddrs: strings.Split(os.Getenv("H98_SENT"), ","), SentinelPassword: pw, Password: pw, MaxRetries: -1, ReadTimeout: time.Second, WriteTimeout: time.Second, Dialer: func(ctx context.Context, network, addr string) (net.Conn, error) {
		target, ok := mapping[addr]
		if !ok {
			return nil, fmt.Errorf("unknown endpoint %s", addr)
		}
		return dial.DialContext(ctx, "tcp", target)
	}})
	defer client.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 110*time.Second)
	defer cancel()
	write := func(name string, v any) {
		b, e := json.Marshal(v)
		check(e)
		check(os.WriteFile(filepath.Join(os.Getenv("H98_DIR"), name), b, 0600))
	}
	for i := 1; i <= 3; i++ {
		server, _, e := credit98(ctx, db, i, i)
		check(e)
		if server != 1 {
			t.Fatal("initial route")
		}
		check(client.Set(ctx, "stream98", i, 0).Err())
	}
	armed.Store(true)
	_, _, e = credit98(ctx, db, 4, 4)
	if e == nil || !lost.Load() {
		t.Fatal("COMMIT OK not intercepted", e)
	}
	start := time.Now()
	write("ready", true)
	for {
		if _, err := os.Stat(filepath.Join(os.Getenv("H98_DIR"), "cut")); err == nil {
			break
		}
		check(ctx.Err())
		time.Sleep(20 * time.Millisecond)
	}
	// Fixed-rate arrivals continue even while a driver is blocked.
	var offered atomic.Int32
	offered.Store(4)
	go func() {
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for offered.Load() < 40 {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				offered.Add(1)
			}
		}
	}()
	next, sqlRetries, redisRetries, redisID, backlog := 4, 0, 0, 3, 0
	var server int
	var gap, redisGap int64
	for next <= 40 || redisID < 40 {
		check(ctx.Err())
		time.Sleep(180 * time.Millisecond)
		queued := int(offered.Load())
		backlog = max(backlog, queued-next+1)
		if redisID < queued {
			if e = client.Set(ctx, "stream98", queued, 0).Err(); e != nil {
				redisRetries++
			} else {
				redisID = queued
				if redisRetries > 0 && redisGap == 0 {
					redisGap = time.Since(start).Milliseconds()
				}
			}
		}
		if next > queued {
			continue
		}
		var duplicate bool
		server, duplicate, e = credit98(ctx, db, next, next)
		if e != nil {
			if errors.Is(e, errConflict98) {
				t.Fatal(e)
			}
			sqlRetries++
			// Bound pressure on Router while it has no writable destination.
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(time.Duration(min(sqlRetries, 8)) * 100 * time.Millisecond):
			}
			continue
		}
		if server == 1 {
			t.Fatal("old primary accepted retry")
		}
		if next == 4 {
			if !duplicate {
				t.Fatal("acknowledged request disappeared")
			}
			gap = time.Since(start).Milliseconds()
		}
		next++
	}
	_, _, e = credit98(ctx, db, 4, 999)
	if !errors.Is(e, errConflict98) {
		t.Fatal("conflicting retry", e)
	}
	var n, sum, total int
	check(db.QueryRowContext(ctx, "SELECT COUNT(*),SUM(amount),(SELECT total FROM account98) FROM requests98").Scan(&n, &sum, &total))
	if backlog < 2 || gap <= 0 || redisGap <= 0 || n != 40 || sum != 820 || total != 820 || sqlRetries == 0 || redisRetries == 0 || server == 1 {
		t.Fatalf("invalid final state %d %d %d retries %d %d server %d", n, sum, total, sqlRetries, redisRetries, server)
	}
	write("result", map[string]any{
		"peak_pending": backlog,
		"drained_ms":   time.Since(start).Milliseconds(), "server": server, "requests": n, "total": total,
		"lost_commit_ok": true, "duplicate_recognized": true, "conflict_rejected": true,
		"sql_retries": sqlRetries, "redis_retries": redisRetries,
		"sql_resume_ms": gap, "redis_resume_ms": redisGap,
	})
}
