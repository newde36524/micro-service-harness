// harness:integration mysql redis asynq
package demo

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"os"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
	"github.com/hibiken/asynq"
	"github.com/zeromicro/go-zero/core/stores/sqlx"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/test/bufconn"
	"micro-service-template/apps/job/internal/svc"
	"micro-service-template/apps/job/jobtype"
	"micro-service-template/apps/sys/client/demorpc"
	"micro-service-template/apps/sys/pb/demo"
	"micro-service-template/apps/sys/pb/sys"
	"micro-service-template/common/producer"
)

type testConn struct{ cc *grpc.ClientConn }

func (c testConn) Conn() *grpc.ClientConn { return c.cc }

type rpcProbe struct {
	demo.UnimplementedDemoRPCServer
	trace chan bool
}

func (s *rpcProbe) Ping(ctx context.Context, in *sys.Request) (*sys.Response, error) {
	vals := metadata.ValueFromIncomingContext(ctx, "request-id")
	s.trace <- len(vals) == 1 && vals[0] == "request-9"
	return &sys.Response{Pong: in.Ping}, nil
}

type liveResult struct {
	Rows, Published, Calls, Retries int
	Trace, Early, Archived          bool
}

type liveOut struct {
	producer.Producer
	db     *sql.DB
	client *asynq.Client
	queue  string
	early  atomic.Bool
}

func (p *liveOut) Publish(ctx context.Context, task *asynq.Task, _ ...asynq.Option) error {
	var param jobtype.DemoParam
	if err := jobtype.UnmarshalTask(task, &param); err != nil {
		return err
	}
	var n int
	if err := p.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM deliveries WHERE id=?", param.Payload).Scan(&n); err != nil {
		return err
	}
	if n != 1 {
		p.early.Store(true)
	}
	_, err := p.client.EnqueueContext(ctx, task, asynq.Queue(p.queue))
	return err
}

// exerciseLive submits two distinct jobs for one business key and a permanently rejected job.
func exerciseLive(t *testing.T) liveResult {
	t.Helper()
	dsn := os.Getenv("HARNESS91_MYSQL")
	if dsn == "" {
		t.Skip("requires disposable integration dependencies")
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := sql.Open("mysql", dsn)
	check(err)
	defer db.Close()
	until := time.Now().Add(35 * time.Second)
	for db.Ping() != nil {
		if time.Now().After(until) {
			t.Fatal("mysql unavailable")
		}
		time.Sleep(250 * time.Millisecond)
	}
	_, err = db.Exec("CREATE TABLE IF NOT EXISTS deliveries(id VARCHAR(64) PRIMARY KEY) ENGINE=InnoDB")
	check(err)
	_, err = db.Exec("DELETE FROM deliveries")
	check(err)
	lis := bufconn.Listen(1 << 16)
	srv := grpc.NewServer()
	probe := &rpcProbe{trace: make(chan bool, 16)}
	demo.RegisterDemoRPCServer(srv, probe)
	go srv.Serve(lis)
	defer srv.Stop()
	conn, err := grpc.NewClient("passthrough:///demo", grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }), grpc.WithTransportCredentials(insecure.NewCredentials()))
	check(err)
	defer conn.Close()
	opt := asynq.RedisClientOpt{Addr: os.Getenv("HARNESS91_REDIS"), Password: os.Getenv("HARNESS91_PASSWORD")}
	client := asynq.NewClient(opt)
	defer client.Close()
	inspector := asynq.NewInspector(opt)
	defer inspector.Close()
	queue := fmt.Sprintf("input%d", time.Now().UnixNano())
	out := &liveOut{db: db, client: client, queue: queue + "out"}
	handler := &Delivery{svcCtx: &svc.ServiceContext{DemoRPC: demorpc.NewDemoRPC(testConn{conn})}, db: sqlx.NewSqlConnFromDB(db), out: out}
	mux := asynq.NewServeMux()
	mux.HandleFunc(jobtype.DemoTaskKey, func(ctx context.Context, task *asynq.Task) error {
		return handler.ProcessTask(metadata.AppendToOutgoingContext(ctx, "request-id", "request-9"), task)
	})
	server := asynq.NewServer(opt, asynq.Config{Concurrency: 2, Queues: map[string]int{queue: 1}, TaskCheckInterval: 40 * time.Millisecond, DelayedTaskCheckInterval: 100 * time.Millisecond, RetryDelayFunc: func(int, error, *asynq.Task) time.Duration { return 0 }})
	check(server.Start(mux))
	defer server.Shutdown()
	var ids []string
	for _, key := range []string{"duplicate", "duplicate", "reject"} {
		task, err := jobtype.NewDemoTask(jobtype.DemoParam{Payload: key})
		check(err)
		info, err := client.Enqueue(task, asynq.Queue(queue), asynq.MaxRetry(1), asynq.Retention(time.Minute))
		check(err)
		ids = append(ids, info.ID)
	}
	r := liveResult{Trace: true}
	until = time.Now().Add(9 * time.Second)
	for i, id := range ids {
		for {
			info, err := inspector.GetTaskInfo(queue, id)
			check(err)
			if info.State == asynq.TaskStateCompleted || info.State == asynq.TaskStateArchived {
				if i == 2 {
					r.Archived = info.State == asynq.TaskStateArchived
					r.Retries = info.Retried
				} else if info.State != asynq.TaskStateCompleted {
					t.Fatal("duplicate failed")
				}
				break
			}
			if time.Now().After(until) {
				t.Fatal("queue timeout")
			}
			time.Sleep(40 * time.Millisecond)
		}
	}
	check(db.QueryRow("SELECT COUNT(*) FROM deliveries").Scan(&r.Rows))
	queues, err := inspector.Queues()
	check(err)
	if slices.Contains(queues, out.queue) {
		q, err := inspector.GetQueueInfo(out.queue)
		check(err)
		r.Published = q.Pending
	}
	r.Early = out.early.Load()
	for len(probe.trace) > 0 {
		r.Calls++
		if !<-probe.trace {
			r.Trace = false
		}
	}
	t.Logf("live evidence %+v", r)
	return r
}
