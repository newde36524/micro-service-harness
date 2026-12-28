package demo

import (
	"context"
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

// ProcessTask replays the durable intent using the same delivery ID.
func (p *Relay) ProcessTask(ctx context.Context, task *asynq.Task) error {
	id := string(task.Payload())
	var pending bool
	err := p.conn.TransactCtx(ctx, func(ctx context.Context, s sqlx.Session) error {
		var err error
		pending, err = ledger.Save(ctx, s, id)
		return err
	})
	if err != nil {
		return err
	}
	if !pending {
		return nil
	}
	err = p.publisher.Publish(ctx, asynq.NewTask("order:ready", task.Payload()), asynq.TaskID(id))
	if err != nil && !errors.Is(err, asynq.ErrTaskIDConflict) {
		return err
	}
	return ledger.Mark(ctx, p.conn, id)
}
