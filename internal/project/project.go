// Package project separates the local Git worktree identity from its portable template label.
package project

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
)

// Identity.Key is the immutable database partition. Path is used only for local filesystem operations.
type Identity struct{ Key, Path, Template string }

var validName = regexp.MustCompile("^[a-z0-9][a-z0-9._-]{0,63}$")

// Template returns the exact family and version declared by a project, or empty for a standalone project.
func Template(root string) (string, error) {
	path := filepath.Join(root, ".harness.yaml")
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > 8192 {
		return "", errors.New("invalid .harness.yaml file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var cfg struct {
		Template struct {
			ID      string `yaml:"id"`
			Version int    `yaml:"version"`
		} `yaml:"template"`
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err = dec.Decode(&cfg); err != nil {
		return "", err
	}
	if dec.Decode(new(any)) != io.EOF || !validName.MatchString(cfg.Template.ID) || cfg.Template.Version < 1 {
		return "", errors.New("expected one template.id and positive template.version")
	}
	return fmt.Sprintf("%s@%d", cfg.Template.ID, cfg.Template.Version), nil
}

// marker uses the worktree's own gitdir, not the common directory shared by linked worktrees.
func marker(root string) (string, error) {
	dir := filepath.Join(root, ".git")
	fi, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if fi.Mode().IsRegular() {
		b, err := exec.Command("git", "-C", root, "rev-parse", "--absolute-git-dir").Output()
		if err != nil {
			return "", err
		}
		dir = strings.TrimSpace(string(b))
		if !filepath.IsAbs(dir) {
			return "", errors.New("invalid gitdir")
		}
	} else if !fi.IsDir() {
		return "", errors.New("unsupported gitdir")
	}
	return filepath.Join(dir, "micro-service-harness.id"), nil
}

func readID(path string) (string, error) {
	fi, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() || fi.Size() > 64 {
		return "", errors.New("invalid project marker")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(string(b))
	if uuid.Validate(id) != nil || len(id) != 36 {
		return "", errors.New("invalid project UUID")
	}
	return "project:" + id, nil
}

func saveID(path, key string) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".harness-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = fmt.Fprintln(f, strings.TrimPrefix(key, "project:"))
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

// Resolve accepts a move when the original marker is no longer present. A copied
// .git must be initialized explicitly before it receives its own identity.
func Resolve(db *sql.DB, root string, init bool) (Identity, error) {
	p := Identity{Path: root}
	var err error
	if p.Template, err = Template(root); err != nil {
		return p, err
	}
	file, err := marker(root)
	if err != nil {
		return p, err
	}
	tx, err := db.Begin()
	if err != nil {
		return p, err
	}
	defer tx.Rollback()
	if p.Key, err = readID(file); err != nil {
		return p, err
	}
	var last, bound string
	err = tx.QueryRow("SELECT path,template FROM identities WHERE project=?", p.Key).Scan(&last, &bound)
	known := err == nil
	if !known && !errors.Is(err, sql.ErrNoRows) {
		return p, err
	}
	if known && last != root {
		// A physical copy may carry the marker. Never expose the original project's data there.
		old, er := marker(last)
		if er != nil && !os.IsNotExist(er) {
			return p, er
		}
		if er == nil {
			prev, er := readID(old)
			if er != nil {
				return p, er
			}
			if prev == p.Key {
				if !init {
					return p, errors.New("copied project: run harness init --apply to assign a new ID")
				}
				p.Key = ""
				known = false
			}
		}
	}
	if !init && (!known || p.Template != bound) {
		return p, errors.New("new project or template binding changed: run harness init --apply")
	}
	if known && last == root && bound == p.Template {
		return p, nil
	}
	if !known {
		if p.Key == "" {
			p.Key = "project:" + uuid.NewString()
			if err = saveID(file, p.Key); err != nil {
				return p, err
			}
		}
		// v3 stored absolute paths. Rekey every project-owned row in one transaction.
		for _, table := range []string{"projects", "turns", "events", "rules", "applications", "profiles", "checks", "reports", "jobs", "evaluations", "m5_tasks", "m5_checks", "m5_tests", "m5_rules", "m5_trials"} {
			if _, err = tx.Exec("UPDATE "+table+" SET root=? WHERE root=?", p.Key, root); err != nil {
				return p, err
			}
		}
	}
	_, err = tx.Exec("INSERT INTO identities(project,path,template) VALUES(?,?,?) ON CONFLICT(project) DO UPDATE SET path=excluded.path,template=excluded.template", p.Key, root, p.Template)
	if err != nil {
		return p, err
	}
	return p, tx.Commit()
}
