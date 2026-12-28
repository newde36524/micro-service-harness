package debit

import (
	"bufio"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/rpc"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

type Risk struct {
	calls int
	mu    sync.Mutex
}

func (r *Risk) Check(id string, out *bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if id == "deny" {
		return errors.New("denied")
	}
	*out = true
	return nil
}
func (r *Risk) Count(_ int, n *int) error { r.mu.Lock(); defer r.mu.Unlock(); *n = r.calls; return nil }

// TestRiskProcess runs in a separate process with an ephemeral loopback port.
func TestRiskProcess(t *testing.T) {
	if os.Getenv("M85_CHILD") != "yes" {
		t.SkipNow()
	}
	srv := rpc.NewServer()
	if err := srv.Register(&Risk{}); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	fmt.Println(l.Addr())
	c, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	srv.ServeConn(c)
}

type Reject struct{ cause error }

func (r Reject) Check(string) error { return r.cause }
func TestDebit(t *testing.T) {
	child := exec.Command(os.Args[0], "-test.run=^TestRiskProcess$", "-test.timeout=5s")
	child.Env = append(os.Environ(), "M85_CHILD=yes")
	pipe, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { child.Process.Kill(); child.Wait() }()
	scanner := bufio.NewScanner(pipe)
	if !scanner.Scan() {
		t.Fatal("RPC startup")
	}
	conn, err := net.DialTimeout("tcp", scanner.Text(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	client := rpc.NewClient(conn)
	defer client.Close()
	remote := Remote{client}
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "account.db")+"?_pragma=busy_timeout(3000)&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(4)
	if _, err = db.Exec("CREATE TABLE account(balance INTEGER); INSERT INTO account VALUES(100); CREATE TABLE requests(id TEXT PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	reset := func(t *testing.T) {
		t.Helper()
		if _, err := db.Exec("DELETE FROM requests; UPDATE account SET balance=100"); err != nil {
			t.Fatal(err)
		}
	}
	check := func(t *testing.T, balance, count int) {
		var b, c int
		if err := db.QueryRow("SELECT balance,(SELECT count(*) FROM requests) FROM account").Scan(&b, &c); err != nil {
			t.Fatal(err)
		}
		if b != balance || c != count {
			t.Fatalf("balance=%d requests=%d", b, c)
		}
	}
	t.Run("DynamicPolicyRollback", func(t *testing.T) {
		reset(t)
		sentinel := errors.New("local rejection")
		if Charge(db, Reject{sentinel}, "local") != sentinel {
			t.Error("lost original error")
		}
		check(t, 100, 0)
	})
	t.Run("RPCFailureRollback", func(t *testing.T) {
		reset(t)
		if err := Charge(db, remote, "deny"); err == nil || err.Error() != "denied" {
			t.Error("lost remote error")
		}
		check(t, 100, 0)
	})
	t.Run("ConcurrentDuplicateDebit", func(t *testing.T) {
		reset(t)
		var prior int
		if err := client.Call("Risk.Count", 0, &prior); err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		done := make(chan error, 16)
		for range 16 {
			go func() { <-start; done <- Charge(db, remote, "order") }()
		}
		close(start)
		for range 16 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		check(t, 90, 1)
		var calls int
		if err := client.Call("Risk.Count", 0, &calls); err != nil || calls != prior+1 {
			t.Fatal(calls, err)
		}
	})
}
