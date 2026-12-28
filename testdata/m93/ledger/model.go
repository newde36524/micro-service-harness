package ledger

import (
	"context"
	"fmt"
	sq "github.com/Masterminds/squirrel"
	"github.com/zeromicro/go-zero/core/stores/sqlx"
)

const prefix = "shop_"
const orders = prefix + "orders"
const events = prefix + "outbox"
const receipts = prefix + "inbox"

type Order struct {
	Tenant  string `db:"tenant_id"`
	ID      string `db:"id"`
	Amount  int64  `db:"amount"`
	Applied int64  `db:"applied"`
}
type Event struct {
	Tenant string `db:"tenant_id"`
	ID     string `db:"id"`
	Amount int64  `db:"amount"`
	Sent   int64  `db:"sent"`
}

func Save(ctx context.Context, s sqlx.Session, e Event) error {
	q, args, err := sq.Insert(orders).Columns("tenant_id", "id", "amount", "applied").Values(e.Tenant, e.ID, e.Amount, 0).Suffix("ON DUPLICATE KEY UPDATE id=id").ToSql()
	if err != nil {
		return err
	}
	if _, err = s.ExecCtx(ctx, q, args...); err != nil {
		return err
	}
	_, err = s.ExecCtx(ctx, fmt.Sprintf("INSERT INTO %s (tenant_id,id,amount,sent) VALUES (?,?,?,0) ON DUPLICATE KEY UPDATE id=id", events), e.Tenant, e.ID, e.Amount)
	return err
}
func Pending(ctx context.Context, s sqlx.Session) ([]Event, error) {
	q, args, err := sq.Select("tenant_id", "id", "amount", "sent").From(events).Where(sq.Eq{"sent": 0}).OrderBy("id").Limit(10).ToSql()
	if err != nil {
		return nil, err
	}
	var rows []Event
	err = s.QueryRowsCtx(ctx, &rows, q, args...)
	return rows, err
}
func Mark(ctx context.Context, s sqlx.Session, e Event) error {
	q, args, err := sq.Update(events).Set("sent", 1).Where(sq.Eq{"tenant_id": e.Tenant, "id": e.ID}).ToSql()
	if err != nil {
		return err
	}
	_, err = s.ExecCtx(ctx, q, args...)
	return err
}
func Claim(ctx context.Context, s sqlx.Session, e Event) (bool, error) {
	q, args, err := sq.Insert(receipts).Columns("tenant_id", "id").Values(e.Tenant, e.ID).Suffix("ON DUPLICATE KEY UPDATE id=id").ToSql()
	if err != nil {
		return false, err
	}
	res, err := s.ExecCtx(ctx, q, args...)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}
func Apply(ctx context.Context, s sqlx.Session, e Event) error {
	_, err := s.ExecCtx(ctx, "UPDATE "+orders+" SET applied=applied+? WHERE tenant_id=? AND id=?", e.Amount, e.Tenant, e.ID)
	return err
}
