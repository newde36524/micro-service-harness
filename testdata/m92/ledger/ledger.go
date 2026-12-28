// Package ledger stores the business row and its delivery intent atomically.
package ledger

import (
	"context"
	"github.com/zeromicro/go-zero/core/stores/sqlx"
)

func Save(ctx context.Context, s sqlx.Session, id string) (bool, error) {
	if _, err := s.ExecCtx(ctx, "INSERT INTO orders(id) VALUES (?) ON DUPLICATE KEY UPDATE id=id", id); err != nil {
		return false, err
	}
	if _, err := s.ExecCtx(ctx, "INSERT INTO order_outbox(id,sent) VALUES (?,0) ON DUPLICATE KEY UPDATE id=id", id); err != nil {
		return false, err
	}
	var sent int
	err := s.QueryRowCtx(ctx, &sent, "SELECT sent FROM order_outbox WHERE id=? FOR UPDATE", id)
	return sent == 0, err
}
func Mark(ctx context.Context, s sqlx.Session, id string) error {
	_, err := s.ExecCtx(ctx, "UPDATE order_outbox SET sent=1 WHERE id=?", id)
	return err
}
