package memory

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/newde36524/micro-service-harness/internal/induction"
	"github.com/newde36524/micro-service-harness/internal/metrics"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Store uses one connection per process. SQLite serializes independent hook writers.
type Store struct{ *sql.DB }

const schema = `
CREATE TABLE IF NOT EXISTS projects(root TEXT PRIMARY KEY, enabled INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS turns(root TEXT, session TEXT, turn TEXT, created INTEGER DEFAULT(unixepoch()), PRIMARY KEY(root,session,turn));
CREATE TABLE IF NOT EXISTS events(id INTEGER PRIMARY KEY, dedup TEXT UNIQUE,root TEXT,session TEXT,turn TEXT,kind TEXT,ref TEXT,summary TEXT,created INTEGER DEFAULT(unixepoch()));
CREATE INDEX IF NOT EXISTS timeline ON events(root,session,turn,id);
CREATE INDEX IF NOT EXISTS expiry ON events(created);
CREATE TABLE IF NOT EXISTS rules(id TEXT PRIMARY KEY,root TEXT,key TEXT,active INTEGER,version INTEGER,UNIQUE(root,key));
CREATE TABLE IF NOT EXISTS feedback(event INTEGER PRIMARY KEY,rule TEXT,decision TEXT,created INTEGER DEFAULT(unixepoch()));
CREATE TABLE IF NOT EXISTS applications(root TEXT,session TEXT,turn TEXT,rule TEXT,version INTEGER, created INTEGER DEFAULT(unixepoch()),PRIMARY KEY(root,session,turn,rule));
CREATE TABLE IF NOT EXISTS profiles(root TEXT PRIMARY KEY,body TEXT,strict INTEGER);
CREATE TABLE IF NOT EXISTS checks(id INTEGER PRIMARY KEY,root TEXT,session TEXT,turn TEXT,body TEXT,state TEXT,blocked INTEGER DEFAULT 0,report TEXT DEFAULT '',hash TEXT DEFAULT '',result TEXT DEFAULT '',verified INTEGER,exit_code INTEGER,packages TEXT,created INTEGER DEFAULT(unixepoch()),UNIQUE(root,session,turn));
CREATE INDEX IF NOT EXISTS check_turn ON checks(root,turn);
CREATE TABLE IF NOT EXISTS reports(id INTEGER PRIMARY KEY,root TEXT,session TEXT,turn TEXT,report TEXT,retry INTEGER,created INTEGER DEFAULT(unixepoch()));
CREATE INDEX IF NOT EXISTS report_root ON reports(root,id);
` + learningSchema + scopeSchema + metrics.Schema

// Open initializes the local database on first use and rejects unknown versions.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "state.db")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	f.Close()
	u := url.URL{Scheme: "file", Path: path}
	db, err := sql.Open("sqlite", u.String()+"?_pragma=busy_timeout(500)&_pragma=foreign_keys(1)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var v int
	err = db.QueryRow("PRAGMA user_version").Scan(&v)
	if err == nil && (v >= 0 && v < 5) {
		_, err = db.Exec("PRAGMA journal_mode=WAL")
		if err == nil {
			var tx *sql.Tx
			tx, err = db.Begin()
			if err == nil {
				defer tx.Rollback()
				err = tx.QueryRow("PRAGMA user_version").Scan(&v)
				if err == nil && v < 5 {
					_, err = tx.Exec(schema)
					if err == nil {
						err = metrics.Migrate(tx)
					}
				}
				if err == nil {
					err = tx.Commit()
				} else {
					tx.Rollback()
				}
			}
		}
	} else if err == nil && v != 5 {
		err = errors.New("unsupported schema")
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	if _, err = db.Exec(branchSchema + autoTestSchema + metrics.RuntimeSchema + normSchema + guidanceSchema + graphSchema + dynamicSchema + opportunitySchema + lifecycleSchema + auditSchema + guardSchema + semanticSchema + inductionSchema + metrics.EvidenceSchema + `CREATE TABLE IF NOT EXISTS m13_stack(project TEXT PRIMARY KEY,language TEXT NOT NULL,framework TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS m12_paths(path TEXT PRIMARY KEY,project TEXT UNIQUE NOT NULL,registered INTEGER NOT NULL DEFAULT 1);
CREATE TABLE IF NOT EXISTS m104_writers(root TEXT,path TEXT,session TEXT,turn TEXT,ref TEXT,conflict INTEGER DEFAULT 0,created INTEGER DEFAULT(unixepoch()),PRIMARY KEY(root,path,session,turn,ref));
CREATE TABLE IF NOT EXISTS weekly(root TEXT,until INTEGER,body TEXT,PRIMARY KEY(root,until));
CREATE TABLE IF NOT EXISTS delivered(root TEXT PRIMARY KEY,until INTEGER);
CREATE TABLE IF NOT EXISTS reminders(rule TEXT PRIMARY KEY,sent INTEGER);`); err != nil {
		db.Close()
		return nil, err
	}
	if err = backfillRetry(db); err != nil {
		db.Close()
		return nil, err
	}
	if err = metrics.Backfill(db); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db}, nil
}

// Event carries a transient prompt. Summary and IDs must already be sanitized.
type Event struct {
	LateID                                                          int64
	StopID                                                          int64
	Model                                                           string
	Dir                                                             string // Physical path for filesystem checks. Root is the logical project key.
	Root, Session, Turn, Kind, Ref, Summary, Prompt, ToolArgs, Last string
	Active                                                          bool
}

// Record atomically deduplicates evidence, learns explicit corrections and returns advice.
func (s *Store) Record(ctx context.Context, e Event) (string, error) {
	return s.RecordHook(ctx, &e)
}
func (s *Store) RecordHook(ctx context.Context, input *Event) (string, error) {
	input.LateID = 0
	input.StopID = 0
	e := *input
	if e.Session == "" || e.Turn == "" && e.Kind != "SessionStart" {
		return "", nil
	}
	tx, err := s.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var enabled bool
	err = tx.QueryRow("SELECT enabled FROM projects WHERE root=?", e.Root).Scan(&enabled)
	if errors.Is(err, sql.ErrNoRows) || !enabled && err == nil {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var repeat bool
	if e.Kind == "Stop" {
		var progress int64
		if err = tx.QueryRow("SELECT coalesce(max(CASE WHEN kind IN ('PostModelRequest','PostToolUse','UserPromptSubmit') THEN id END),0),count(CASE WHEN kind='Stop' THEN 1 END)>0 FROM events WHERE root=? AND session=? AND turn=?", e.Root, e.Session, e.Turn).Scan(&progress, &repeat); err != nil {
			return "", err
		}
		e.Ref = fmt.Sprintf("stop:%d:%t", progress, e.Active)
	}
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{e.Root, e.Session, e.Turn, e.Kind, e.Ref}, "\x00"))))
	res, err := tx.Exec("INSERT OR IGNORE INTO events(dedup,root,session,turn,kind,ref,summary) VALUES(?,?,?,?,?,?,?)", key, e.Root, e.Session, e.Turn, e.Kind, e.Ref, e.Summary)
	if err != nil {
		return "", err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return "", nil
	}
	eventID, err := res.LastInsertId()
	if err != nil {
		return "", err
	}
	if e.Turn != "" {
		if _, err = tx.Exec("INSERT OR IGNORE INTO turns(root,session,turn) VALUES(?,?,?)", e.Root, e.Session, e.Turn); err != nil {
			return "", err
		}
	}
	if e.Kind == "SessionStart" {
		_, _ = tx.Exec("DELETE FROM m88_turns WHERE created<unixepoch()-86400")
		for _, table := range []string{"m14_filtered", "events", "turns", "applications", "feedback", "checks", "reports", "jobs", "observations", "m6_changes", "m6_focus", "m6_tools"} {
			if _, err = tx.Exec("DELETE FROM "+table+" WHERE created<?", time.Now().Add(-14*24*time.Hour).Unix()); err != nil {
				return "", err
			}
		}
	}
	if e.Kind == "PreToolUse" || e.Kind == "PostToolUse" {
		if err = observeChange(tx, e, eventID); err != nil {
			return "", err
		}
	}
	if e.Kind == "PostToolUse" {
		note, er := lateRecall(tx, e, eventID)
		if er != nil {
			return "", er
		}
		if note != "" {
			input.LateID = eventID
		}
		return note, tx.Commit()
	}
	if e.Kind == "Stop" {
		input.StopID = eventID
		if _, err = tx.Exec("INSERT INTO m64_stops(event,active) VALUES(?,?)", eventID, e.Active); err != nil {
			return "", err
		}
		if repeat {
			return "", tx.Commit()
		}
		if err = scoreRetest(tx, e); err != nil {
			return "", err
		}
		if err = finishNorm(tx, e); err != nil {
			return "", err
		}
		if err = captureOpportunities(tx, e); err != nil {
			return "", err
		}
		if err = assessment(tx, e); err != nil {
			return "", err
		}
		if err = finishInduction(tx, e); err != nil {
			return "", err
		}
		if _, err = tx.Exec("UPDATE m5_tasks SET finished=unixepoch() WHERE root=? AND turn=?", e.Root, e.Turn); err != nil {
			return "", err
		}
	}
	var out []string
	if e.Kind == "UserPromptSubmit" {
		holdout, err := metrics.Begin(tx, e.Root, e.Turn, e.Prompt, e.Model)
		if err != nil {
			return "", err
		}
		if !holdout && wantsBranches(e.Prompt) {
			if _, err = tx.Exec("INSERT OR IGNORE INTO m88_turns SELECT root,?,?,unixepoch() FROM m86_auto WHERE root=? AND dir=?", e.Session, e.Turn, e.Root, e.Dir); err != nil {
				return "", err
			}
		}
		learn, hits := Match(e.Prompt)
		if learn == "" {
			intent := Local{}.Classify(e.Prompt)
			if intent.Key == "" {
				if field := induction.Focus(e.Prompt); field != "" {
					if err = planInduction(tx, e, eventID, field); err != nil {
						return "", err
					}
				} else if request, er := semanticRequest(tx, e, eventID); er != nil {
					return "", er
				} else if request != "" {
					out = append(out, request)
					hits = nil
				} else if !explicit.MatchString(e.Prompt) && !strings.HasPrefix(e.Prompt, "纠正") {
					more, er := learnedHits(tx, e.Root, e.Prompt)
					if er != nil {
						return "", er
					}
					hits = append(hits, more...)
					if !holdout && !skipOpportunity.MatchString(e.Prompt) {
						if err = freezeEligible(tx, e); err != nil {
							return "", err
						}
						if err = allowDynamic(tx, e, eventID); err != nil {
							return "", err
						}
					}
					extra, er := semanticHits(tx, e.Root, e.Prompt)
					if er != nil {
						return "", er
					}
					hits = append(hits, extra...)
					norms, er := normHits(tx, e)
					if er != nil {
						return "", er
					}
					hits = append(hits, norms...)
				}
			}
			if intent.Key != "" {
				hits = nil
				if err = enqueue(tx, e, eventID, intent); err != nil {
					return "", err
				}
			}
		}
		var templates []string
		for _, r := range hits {
			id, version, err := resolveRule(tx, e.Root, r.Key)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return "", err
			}
			display := r.Key
			if strings.HasPrefix(r.Key, "learned.norm.") {
				display = "norm"
			}
			if strings.HasPrefix(r.Key, "learned.semantic.") {
				display = "semantic"
			}
			msg := fmt.Sprintf("[harness:%s v%d %s] %s", id, version, display, r.Advice)
			if len(out) >= 3 || len([]rune(strings.Join(append(out, msg), "\n"))) > 600 {
				break
			}
			if err = metrics.Exposure(tx, e.Root, e.Turn, r.Key, id, version, !holdout); err != nil {
				return "", err
			}
			if holdout {
				continue
			}
			if _, err = tx.Exec("INSERT INTO applications(root,session,turn,rule,version) VALUES(?,?,?,?,?)", e.Root, e.Session, e.Turn, id, version); err != nil {
				return "", err
			}
			if strings.HasPrefix(r.Key, "learned.norm.") {
				if err = armRuntime(tx, e, id); err != nil {
					return "", err
				}
			}
			if strings.HasPrefix(r.Key, "learned.norm.") || strings.HasPrefix(r.Key, "learned.semantic.") {
				if err = armGuard(tx, e, id, version); err != nil {
					return "", err
				}
			}
			if strings.HasPrefix(r.Key, "learned.semantic.") {
				templates = append(templates, "HARNESS62|"+id+"|判断")
			}
			out = append(out, msg)
		}
		if len(templates) > 0 {
			out = append(out, selfPrompt+"\n"+strings.Join(templates, "\n"))
		}
		if !holdout && learn == "" && len(out) == 0 {
			req, er := normRequest(tx, e)
			if er != nil {
				return "", er
			}
			if req != "" {
				out = append(out, req)
			}
		}
		if learn != "" {
			// An explicit reminder already satisfied by inheritance stays inherited.
			if _, _, lookup := resolveRule(tx, e.Root, learn); lookup == nil {
				var local bool
				if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM rules WHERE root=? AND key=?)", e.Root, learn).Scan(&local); err != nil {
					return "", err
				}
				if !local {
					return strings.Join(out, "\n"), tx.Commit()
				}
			} else if !errors.Is(lookup, sql.ErrNoRows) {
				return "", lookup
			}
			var b [8]byte
			if _, err = rand.Read(b[:]); err != nil {
				return "", err
			}
			if _, err = tx.Exec("INSERT OR IGNORE INTO rules VALUES(?,?,?,1,1)", hex.EncodeToString(b[:]), e.Root, learn); err != nil {
				return "", err
			}
			var cid string
			if er := tx.QueryRow("SELECT r.id FROM rules r JOIN cards c ON c.rule=r.id WHERE root=? AND key=? AND c.status='candidate'", e.Root, learn).Scan(&cid); er == nil {
				if er = transition(tx, cid, "candidate", "active", "explicit user preference"); er != nil {
					return "", er
				}
			} else if !errors.Is(er, sql.ErrNoRows) {
				return "", er
			}
			if _, err = tx.Exec("INSERT INTO feedback(event,rule,decision) SELECT ?,id,CASE active WHEN 1 THEN 'explicit' ELSE 'disabled' END FROM rules WHERE root=? AND key=?", eventID, e.Root, learn); err != nil {
				return "", err
			}
		}
	}
	return strings.Join(out, "\n"), tx.Commit()
}
