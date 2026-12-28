package debit

import "database/sql"

// Charge debits an account once for a request ID. The policy is injected.
func Charge(db *sql.DB, policy Policy, id string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec("INSERT OR IGNORE INTO requests VALUES(?)", id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	if _, err = tx.Exec("UPDATE account SET balance=balance-10"); err != nil {
		return err
	}
	if err = policy.Check(id); err != nil {
		return err
	}
	return tx.Commit()
}
