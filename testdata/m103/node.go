// Standalone worker for the disposable M10.3 database.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	_ "github.com/go-sql-driver/mysql"
	"os"
	"strconv"
	"sync"
	"time"
)

func must(e error) {
	if e != nil {
		panic(e)
	}
}
func main() {
	db, e := sql.Open("mysql", "probe:"+os.Getenv("H103_PW")+"@tcp("+os.Getenv("H103_ADDR")+")/h97?timeout=2s&readTimeout=5s&writeTimeout=5s&interpolateParams=true")
	must(e)
	defer db.Close()
	db.SetMaxOpenConns(16)
	db.SetMaxIdleConns(16)
	seconds, e := strconv.Atoi(os.Getenv("H103_SECONDS"))
	must(e)
	base, e := strconv.Atoi(os.Getenv("H103_BASE"))
	must(e)
	if seconds < 1 || (base != 0 && base != 16) {
		panic("invalid workload")
	}
	deadline := time.Now().Add(time.Duration(seconds) * time.Second)
	var wg sync.WaitGroup
	type Stat struct {
		Count, Retry, MaxUS int64
		Buckets             [10]int64
	}
	var stats [16]Stat
	for i := range stats {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := base + i
			st := &stats[i]
			for time.Now().Before(deadline) {
				start := time.Now()
				seq := st.Count + 1
				for attempt := 0; ; attempt++ {
					if attempt == 6 {
						panic(fmt.Sprintf("stream %d stalled at %d", id, seq))
					}
					ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
					res, err := db.ExecContext(ctx, "UPDATE streams103 SET seq=?,total=total+?,stamp=NOW(6) WHERE id=? AND seq=?", seq, seq, id, seq-1)
					cancel()
					if err == nil {
						n, err := res.RowsAffected()
						must(err)
						if n == 1 {
							break
						}
						var current int64
						must(db.QueryRow("SELECT seq FROM streams103 WHERE id=?", id).Scan(&current))
						if current != seq {
							panic("sequence divergence")
						}
						break
					}
					st.Retry++
					time.Sleep(time.Duration(attempt+1) * 50 * time.Millisecond)
				}
				st.Count++
				us := time.Since(start).Microseconds()
				if us > st.MaxUS {
					st.MaxUS = us
				}
				idx := 0
				for idx < 9 && us > 1000<<idx {
					idx++
				}
				st.Buckets[idx]++
				// Keep a bounded, reproducible offered load on the shared desktop.
				time.Sleep(10 * time.Millisecond)
			}
		}(i)
	}
	wg.Wait()
	must(json.NewEncoder(os.Stdout).Encode(stats))
}
