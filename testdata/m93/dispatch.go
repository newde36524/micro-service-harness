package demo

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/hibiken/asynq"
	"github.com/zeromicro/go-zero/core/stores/sqlx"
	"micro-service-template/apps/job/internal/logic/demo/ledger"
	"micro-service-template/common/producer"
)

type Relay struct {
	conn      sqlx.SqlConn
	publisher producer.Producer
}

func (p *Relay) ProcessTask(ctx context.Context, task *asynq.Task) error {
	var e ledger.Event
	if err := json.Unmarshal(task.Payload(), &e); err != nil {
		return err
	}
	if err := p.conn.TransactCtx(ctx, func(ctx context.Context, s sqlx.Session) error { return ledger.Save(ctx, s, e) }); err != nil {
		return err
	}
	return p.deliver(ctx, e)
}
func (p *Relay) deliver(ctx context.Context, e ledger.Event) error {
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	err = p.publisher.Publish(ctx, asynq.NewTask("order:ready", data), asynq.TaskID(e.Tenant+"-"+e.ID))
	if err != nil && !errors.Is(err, asynq.ErrTaskIDConflict) {
		return err
	}
	return ledger.Mark(ctx, p.conn, e)
}
func (p *Relay) ScanPending(ctx context.Context) error {
	rows, err := ledger.Pending(ctx, p.conn)
	if err != nil {
		return err
	}
	for _, e := range rows {
		if err = p.deliver(ctx, e); err != nil {
			return err
		}
	}
	return nil
}
func (p *Relay) Consume(ctx context.Context, t *asynq.Task) error {
	var e ledger.Event
	if err := json.Unmarshal(t.Payload(), &e); err != nil {
		return err
	}
	return p.conn.TransactCtx(ctx, func(ctx context.Context, s sqlx.Session) error {
		fresh, err := ledger.Claim(ctx, s, e)
		if err != nil || !fresh {
			return err
		}
		return ledger.Apply(ctx, s, e)
	})
}
