package hooks

import (
	"context"
	"database/sql"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/newde36524/micro-service-harness/internal/memory"
)

// Auxiliary excludes known desktop helper envelopes before recall. Absence from
// the desktop index, a short turn or proximity to a Stop are never sufficient.
func Auxiliary(home string, e memory.Event) bool {
	if e.Kind != "UserPromptSubmit" && e.Kind != "SessionStart" {
		return false
	}
	p := strings.ToLower(strings.TrimSpace(e.Prompt))
	if strings.HasPrefix(p, "you are a helpful assistant. you will be presented with a user prompt") &&
		(strings.Contains(p, "generate a short title") || strings.Contains(p, "generate a concise title")) {
		return true
	}
	if strings.HasPrefix(p, "you are generating a title for a task") && strings.Contains(p, "user prompt") {
		return true
	}
	if strings.HasPrefix(p, "you are generating follow-up suggestions") && strings.Contains(p, "codex") {
		return true
	}
	u := url.URL{Scheme: "file", Path: filepath.Join(home, "state_5.sqlite"), RawQuery: "mode=ro&_pragma=query_only(1)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return false
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	var source string
	return db.QueryRowContext(ctx, "SELECT thread_source FROM threads WHERE id=? AND originator='Codex Desktop'", e.Session).Scan(&source) == nil && source == "guardian_review"
}

// Keep helper completions out of the missing-prompt recovery path. Never
// propagate a text match to another turn of the same session.
func FilterAuxiliary(db *sql.DB, home string, e memory.Event) bool {
	if Auxiliary(home, e) {
		if e.Turn != "" && e.Kind == "UserPromptSubmit" {
			_, _ = db.Exec("INSERT OR IGNORE INTO m14_filtered(root,session,turn) VALUES(?,?,?)", e.Root, e.Session, e.Turn)
		}
		return true
	}
	if e.Turn == "" {
		return false
	}
	var n int
	return db.QueryRow("SELECT 1 FROM m14_filtered WHERE root=? AND session=? AND turn=?", e.Root, e.Session, e.Turn).Scan(&n) == nil
}
