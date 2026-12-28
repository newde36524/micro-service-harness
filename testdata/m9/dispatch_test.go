package demo

import (
	"context"
	"database/sql"
	"net"
	"testing"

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
	_ "modernc.org/sqlite"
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

type result struct {
	Err             error
	Trace           bool
	Rows, Published int
	Early           bool
}
type recorder struct {
	producer.Producer
	db *sql.DB
	r  *result
}

func (p *recorder) Publish(ctx context.Context, task *asynq.Task, _ ...asynq.Option) error {
	var n int
	if p.db.Stats().InUse > 0 {
		p.r.Early = true
	} else if err := p.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM deliveries").Scan(&n); err != nil || n != 1 {
		p.r.Early = true
	}
	p.r.Published++
	return nil
}

// exercise runs the template task through the mux, a real in-memory gRPC connection and sqlx.
// "reject" forces a rollback. "duplicate" submits twice. "commit-fail" violates a deferred key.
func exercise(t *testing.T, mode string) result {
	t.Helper()
	lis := bufconn.Listen(1 << 16)
	srv := grpc.NewServer()
	probe := &rpcProbe{trace: make(chan bool, 8)}
	demo.RegisterDemoRPCServer(srv, probe)
	go srv.Serve(lis)
	defer srv.Stop()
	conn, err := grpc.NewClient("passthrough:///demo", grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	db, err := sql.Open("sqlite", "file:dispatch?mode=memory&cache=shared&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TABLE allowed(id TEXT PRIMARY KEY);INSERT INTO allowed VALUES('ok'),('duplicate'),('reject');CREATE TABLE deliveries(id TEXT PRIMARY KEY REFERENCES allowed(id) DEFERRABLE INITIALLY DEFERRED)"); err != nil {
		t.Fatal(err)
	}
	var r result
	p := &Delivery{svcCtx: &svc.ServiceContext{DemoRPC: demorpc.NewDemoRPC(testConn{conn})}, db: sqlx.NewSqlConnFromDB(db), out: &recorder{db: db, r: &r}}
	mux := asynq.NewServeMux()
	mux.Handle(jobtype.DemoTaskKey, p)
	task, err := jobtype.NewDemoTask(jobtype.DemoParam{Payload: mode})
	if err != nil {
		t.Fatal(err)
	}
	ctx := metadata.AppendToOutgoingContext(t.Context(), "request-id", "request-9")
	r.Err = mux.ProcessTask(ctx, task)
	if mode == "duplicate" && r.Err == nil {
		r.Err = mux.ProcessTask(ctx, task)
	}
	select {
	case r.Trace = <-probe.trace:
	default:
	}
	if err = db.QueryRow("SELECT count(*) FROM deliveries").Scan(&r.Rows); err != nil {
		t.Fatal(err)
	}
	return r
}
func TestDeliveryHappy(t *testing.T) {
	r := exercise(t, "ok")
	if r.Err != nil || r.Rows != 1 || r.Published != 1 {
		t.Fatalf("happy: %+v", r)
	}
}
