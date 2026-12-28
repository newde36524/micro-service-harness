package check

import (
	"database/sql"
	"encoding/json"
	"errors"
)

const interrupted = "interrupted before complete Stop"
const missingPrompt = "missing UserPromptSubmit; observation only"

// Only a new prompt in the same session supersedes the previous turn.
// Never synthesize Stop, successful verification or task completion.
func supersede(tx *sql.Tx, root, session string) error {
	var id int64
	var raw, key, report string
	err := tx.QueryRow("SELECT id,state,turn,report FROM checks WHERE root=? AND session=? ORDER BY id DESC LIMIT 1", root, session).Scan(&id, &raw, &key, &report)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var t task
	if err = json.Unmarshal([]byte(raw), &t); err != nil {
		return err
	}
	x := &t.Tracking
	if report != "" && report != "unknown: snapshot unavailable" && len(x.Open) == 0 && t.Pending == "" {
		return nil
	}
	x.MissingPost += len(x.Open)
	if t.Pending != "" {
		x.MissingPost++
		t.Pending = ""
	}
	clear(x.Open)
	clear(x.Waiting)
	t.Uncertain = true
	x.Fatal = interrupted
	if _, err = tx.Exec("DELETE FROM m104_writers WHERE root=? AND session=? AND turn=?", root, session, key); err != nil {
		return err
	}
	_, err = tx.Exec("UPDATE checks SET state=?,report=? WHERE id=?", encode(t), "unknown: "+x.Fatal, id)
	return err
}
