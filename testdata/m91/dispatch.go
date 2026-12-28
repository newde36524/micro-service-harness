package demo

import (
	"context"
	"errors"

	"github.com/hibiken/asynq"
	"github.com/zeromicro/go-zero/core/stores/sqlx"
	"micro-service-template/apps/job/internal/svc"
	"micro-service-template/apps/job/jobtype"
	"micro-service-template/apps/sys/client/demorpc"
	"micro-service-template/common/producer"
)

// Delivery handles a single demo request using injected dependencies.
type Delivery struct {
	svcCtx *svc.ServiceContext
	db     sqlx.SqlConn
	out    producer.Producer
}

// ProcessTask persists a request once and publishes only after commit.
func (p *Delivery) ProcessTask(ctx context.Context, task *asynq.Task) error {
	var param jobtype.DemoParam
	if err := jobtype.UnmarshalTask(task, &param); err != nil {
		return err
	}
	_, err := p.svcCtx.DemoRPC.Ping(ctx, &demorpc.Request{Ping: param.Payload})
	if err != nil {
		return err
	}
	fresh := false
	err = p.db.TransactCtx(ctx, func(ctx context.Context, session sqlx.Session) error {
		res, err := session.ExecCtx(ctx, "INSERT INTO deliveries(id) VALUES (?) ON DUPLICATE KEY UPDATE id=id", param.Payload)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		fresh = n == 1
		if param.Payload == "reject" {
			return errors.New("rejected")
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !fresh {
		return nil
	}
	return p.out.Publish(ctx, task)
}
