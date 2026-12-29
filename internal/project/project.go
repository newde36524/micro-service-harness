// Package project maps explicitly registered physical directories to local identities.
package project

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	"github.com/google/uuid"
)

const Family = "go-zero-microservice@1"

type Identity struct {
	Key, Path, Template string
	GoModule            bool
}

var ErrUnregistered = errors.New("unregistered project: run harness register in the intended Go project")

// Physical follows aliases before any parent lookup. Never bind the filesystem root.
func Physical(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	path, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || path == filepath.Dir(path) {
		return "", errors.New("expected a project directory")
	}
	return path, nil
}
func boundary(dir string) bool {
	for _, name := range markers {
		if info, err := os.Lstat(filepath.Join(dir, name)); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// FindRoot is used only to select a registration target, never to authorize a Hook.
func FindRoot(dir string) (string, error) {
	path, err := Physical(dir)
	if err != nil {
		return "", err
	}
	for ; path != filepath.Dir(path); path = filepath.Dir(path) {
		if boundary(path) {
			return path, nil
		}
	}
	return "", errors.New("no recognized project manifest above the current directory")
}

// Registered checks the local index without running database migrations or
// backfills for an unrelated Codex session. The caller rechecks after opening.
func Registered(state, dir string) bool {
	u := url.URL{Scheme: "file", Path: filepath.Join(state, "state.db")}
	db, err := sql.Open("sqlite", u.String()+"?mode=ro&_pragma=busy_timeout(500)")
	if err != nil {
		return false
	}
	defer db.Close()
	_, err = lookup(db, dir)
	return err == nil
}

// Register reuses a unique legacy path only on an explicit request. A new clone
// at a different location never inherits project-specific grants.
func Register(db *sql.DB, dir string) (Identity, error) {
	var p Identity
	var err error
	if p.Path, err = Physical(dir); err != nil {
		return p, err
	}
	tx, err := db.Begin()
	if err != nil {
		return p, err
	}
	defer tx.Rollback()
	err = tx.QueryRow("SELECT project FROM m12_paths WHERE path=?", p.Path).Scan(&p.Key)
	if errors.Is(err, sql.ErrNoRows) {
		var n int
		if err = tx.QueryRow("SELECT count(*),coalesce(min(project),'') FROM identities WHERE path=?", p.Path).Scan(&n, &p.Key); err != nil {
			return p, err
		}
		if n > 1 {
			return p, errors.New("ambiguous legacy path; no project selected")
		}
		if n == 0 {
			p.Key = "project:" + uuid.NewString()
			// Preserve older databases that keyed rows directly by physical path.
			for _, table := range []string{"projects", "turns", "events", "rules", "applications", "profiles", "checks", "reports", "jobs", "evaluations", "m5_tasks", "m5_checks", "m5_tests", "m5_rules", "m5_trials"} {
				if _, err = tx.Exec("UPDATE "+table+" SET root=? WHERE root=?", p.Key, p.Path); err != nil {
					return p, err
				}
			}
			if _, err = tx.Exec("INSERT INTO identities VALUES(?,?,?)", p.Key, p.Path, p.Template); err != nil {
				return p, err
			}
		}
		if _, err = tx.Exec("INSERT INTO m12_paths(path,project) VALUES(?,?)", p.Path, p.Key); err != nil {
			return p, err
		}
	} else if err != nil {
		return p, err
	}
	stack, err := Detect(p.Path)
	if err != nil {
		return p, err
	}
	p.Template = stack.Template
	p.GoModule = stack.hasModule()
	if err = bind(tx, p, stack); err != nil {
		return p, err
	}
	var disabled bool
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM m12_paths r JOIN projects p ON r.project=p.root WHERE r.project=? AND registered=1 AND enabled=0)", p.Key).Scan(&disabled); err != nil {
		return p, err
	}
	if disabled {
		return p, errors.New("project paused; use harness projects enable PATH")
	}
	if _, err = tx.Exec("UPDATE m12_paths SET registered=1 WHERE project=?", p.Key); err != nil {
		return p, err
	}
	if _, err = tx.Exec("INSERT INTO projects VALUES(?,1) ON CONFLICT(root) DO UPDATE SET enabled=1", p.Key); err != nil {
		return p, err
	}
	return p, tx.Commit()
}

// Lookup stops at the closest binding, including disabled ones. A nested,
// unregistered module cannot inherit its parent's access.
func Lookup(db *sql.DB, dir string) (Identity, error) {
	p, err := lookup(db, dir)
	if err != nil {
		return p, err
	}
	return refresh(db, p)
}
func lookup(db *sql.DB, dir string) (Identity, error) {
	var p Identity
	path, err := Physical(dir)
	if err != nil {
		return p, err
	}
	for ; path != filepath.Dir(path); path = filepath.Dir(path) {
		var active bool
		err = db.QueryRow(`SELECT r.project,r.path,i.template,r.registered AND p.enabled
 FROM m12_paths r JOIN projects p ON p.root=r.project JOIN identities i ON i.project=r.project AND i.path=r.path WHERE r.path=?`, path).Scan(&p.Key, &p.Path, &p.Template, &active)
		if err == nil && active {
			return p, nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return Identity{}, err
		}
		if err == nil || boundary(path) {
			break
		}
	}
	return Identity{}, ErrUnregistered
}

func Set(db *sql.DB, path, action string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var key string
	if err = tx.QueryRow("SELECT project FROM m12_paths WHERE path=? AND registered=1", path).Scan(&key); err != nil {
		return fmt.Errorf("not registered: %s: %w", path, err)
	}
	if action == "unregister" {
		if _, err = tx.Exec("UPDATE m12_paths SET registered=0 WHERE project=?", key); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("UPDATE projects SET enabled=? WHERE root=?", action == "enable", key); err != nil {
		return err
	}
	return tx.Commit()
}

// Move preserves history only at the user's explicit request. Do not transfer
// the runtime auto-test path grant to a different directory.
func Move(db *sql.DB, old, next string) error {
	old, err := filepath.Abs(old)
	if err != nil {
		return err
	}
	if real, e := filepath.EvalSymlinks(old); e == nil {
		old = real
	} else if os.IsNotExist(e) {
		if base, er := filepath.EvalSymlinks(filepath.Dir(old)); er == nil {
			old = filepath.Join(base, filepath.Base(old))
		}
	} else {
		return e
	}
	next, err = Physical(next)
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var key string
	if err = tx.QueryRow("SELECT project FROM m12_paths WHERE path=? AND registered=1", old).Scan(&key); err != nil {
		return ErrUnregistered
	}
	var taken bool
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM identities WHERE path=?)", next).Scan(&taken); err != nil {
		return err
	}
	if taken {
		return errors.New("destination already has an identity")
	}
	if _, err = tx.Exec("UPDATE identities SET path=? WHERE project=?", next, key); err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE m12_paths SET path=? WHERE project=?", next, key); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM m86_auto WHERE root=?", key); err != nil {
		return err
	}
	stack, err := Detect(next)
	if err != nil {
		return err
	}
	if err = bind(tx, Identity{Key: key, Path: next}, stack); err != nil {
		return err
	}
	return tx.Commit()
}
