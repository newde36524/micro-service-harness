package memory

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Keep provenance in rules.root. Sharing exports just the vetted rule, never
// another project's feedback, observations, policies, evaluation or history.
const scopeSchema = `
CREATE TABLE IF NOT EXISTS identities(project TEXT PRIMARY KEY,path TEXT NOT NULL,template TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS sharing(rule TEXT PRIMARY KEY REFERENCES rules(id),owner TEXT NOT NULL,key TEXT NOT NULL,UNIQUE(owner,key));
CREATE TABLE IF NOT EXISTS scope_log(id INTEGER PRIMARY KEY,rule TEXT,previous TEXT,current TEXT,created INTEGER DEFAULT(unixepoch()));
CREATE TABLE IF NOT EXISTS muted(root TEXT,rule TEXT,PRIMARY KEY(root,rule));
PRAGMA user_version=4;`

// visible uses the same resolution for listing and injection. Local rules win,
// followed by exact template version, framework, language, then global. Pending cards do not mask active rules.
const visible = `WITH visible AS (
 SELECT r.*,coalesce(s.owner,'project') AS scope,
 CASE WHEN s.owner IS NULL THEN 0 WHEN s.owner LIKE 'template:%' THEN 1 WHEN s.owner LIKE 'framework:%' THEN 2 WHEN s.owner LIKE 'language:%' THEN 3 ELSE 4 END AS priority,
 EXISTS(SELECT 1 FROM muted m WHERE m.root=?1 AND m.rule=r.id) AS muted
 FROM rules r LEFT JOIN sharing s ON s.rule=r.id AND (
 s.owner='global'
 OR EXISTS(SELECT 1 FROM m13_stack JOIN identities USING(project) WHERE project=r.root
 AND s.owner IN ('template:'||template,'language:'||language,'framework:'||framework)))
 WHERE (s.owner IS NULL AND r.root=?1) OR s.owner='global'
 OR s.owner=(SELECT 'template:'||template FROM identities JOIN m13_stack USING(project) WHERE project=?1 AND template!='')
 OR s.owner=(SELECT 'language:'||language FROM m13_stack WHERE project=?1 AND language!='')
 OR s.owner=(SELECT 'framework:'||framework FROM m13_stack WHERE project=?1 AND framework!='')
)`

func resolveRule(tx *sql.Tx, root, key string) (string, int, error) {
	var id string
	var version int
	err := tx.QueryRow(visible+`SELECT id,version FROM visible WHERE key=?2 AND active=1 AND NOT muted ORDER BY priority LIMIT 1`, root, key).Scan(&id, &version)
	return id, version, err
}

// Scope atomically moves a set of active, locally owned rules between approved scopes.
func (s *Store) Scope(root, target string, ids []string) error {
	if len(ids) == 0 {
		return errors.New("memory scope project|template|framework|language|global ID ...")
	}
	tx, err := s.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	owner := target
	switch target {
	case "language", "framework":
		var name string
		if err = tx.QueryRow("SELECT "+target+" FROM m13_stack WHERE project=?", root).Scan(&name); err != nil || name == "" {
			return errors.New("no detected " + target + " for this project")
		}
		owner = target + ":" + name
	case "template":
		var family string
		if err = tx.QueryRow("SELECT template FROM identities JOIN m13_stack USING(project) WHERE project=?", root).Scan(&family); err != nil || family == "" {
			return errors.New("project has no template binding")
		}
		owner = "template:" + family
	case "global", "project":
	default:
		return errors.New("unsupported scope")
	}
	for _, id := range ids {
		var key, old string
		var active bool
		err = tx.QueryRow("SELECT r.key,r.active,coalesce(s.owner,'project') FROM rules r LEFT JOIN sharing s ON s.rule=r.id WHERE r.root=? AND r.id=?", root, id).Scan(&key, &active, &old)
		if err != nil {
			return fmt.Errorf("rule %s is not owned by this project: %w", id, err)
		}
		if target != "project" && strings.HasPrefix(key, "learned.norm.") {
			return errors.New("document rules are bound to the source project")
		}
		if target != "project" && !active {
			return errors.New("only active rules may be shared")
		}
		if old == owner {
			continue
		}
		if target == "project" {
			_, err = tx.Exec("DELETE FROM sharing WHERE rule=?", id)
		} else {
			_, err = tx.Exec("INSERT INTO sharing(rule,owner,key) VALUES(?,?,?) ON CONFLICT(rule) DO UPDATE SET owner=excluded.owner", id, owner, key)
		}
		if err != nil {
			return fmt.Errorf("scope conflict for %s: %w", key, err)
		}
		if _, err = tx.Exec("INSERT INTO scope_log(rule,previous,current) VALUES(?,?,?)", id, old, owner); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Mute suppresses a shared rule in one checkout only.
func (s *Store) Mute(root, id string, on bool) error {
	if !on {
		_, err := s.Exec("DELETE FROM muted WHERE root=? AND rule=?", root, id)
		return err
	}
	res, err := s.Exec(visible+"INSERT OR IGNORE INTO muted(root,rule) SELECT ?1,id FROM visible WHERE id=?2 AND scope!='project'", root, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("no unmuted shared rule with that ID")
	}
	return nil
}

// List returns visible rules with usage counters restricted to the current project.
func (s *Store) List(root, filter string) (*sql.Rows, error) {
	return s.Query(visible+`SELECT id,key,active,version,
 coalesce((SELECT status FROM cards WHERE rule=id),CASE active WHEN 1 THEN 'active' ELSE 'disabled' END),
 (SELECT count(*) FROM feedback f JOIN events e ON f.event=e.id WHERE (f.rule=visible.id OR f.rule IN(SELECT source FROM m62_merge WHERE target=visible.id)) AND e.root=?1),
 (SELECT count(*) FROM applications WHERE rule=visible.id AND root=?1),scope,muted,root=?1
 FROM visible WHERE (?2='' OR id=?2) ORDER BY key,priority`, root, filter)
}
