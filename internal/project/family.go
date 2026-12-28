package project

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
)

const Family = "go-zero-microservice@1"
const ancestor = "75fa9557402d1f3c6a94cd1807a6ad7c4a7cf80e"

var goModule = regexp.MustCompile("(?m)^module[ \\t]+([^ \\t\\r\\n]+)")

// Template d154933, normalized to survive replacing the Go module path.
var entryDigest = map[string]string{
	"sys":       "ab0e3ae8cf8aa905b83a964d9e700290e22d6b6cbf9cb9c67db53ddaa93e3e6a",
	"job":       "3a7adb3271162b92dc23cef36b31f5ee0d6295337da5a699c86970c13fa7cd87",
	"listener":  "a957391a5ffedba2b0895709863d7eee44ad7cd06cb10bdc2c03c0a8a880ff61",
	"scheduler": "6e565343a7b1870bc2c78c45561f4084f7af07cdd666145920f070be2fe7b678",
	"admin":     "366655c985a8026ffd5ac9d0531a653660e0ca5a03793983221020ce4cedd8e2",
	"client":    "6b6b47eaa2373438b0353c0e67c420395ffa5e4eed4dc6fa05dbb5526f159ea2",
}

func bounded(root *os.Root, name string) []byte {
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 128<<10 {
		return nil
	}
	b, err := root.ReadFile(name)
	if err != nil {
		return nil
	}
	return b
}

// Detect runs before SQLite or prompt processing. Names, remote URLs,
// project-provided YAML and AGENTS.md alone never grant family membership.
func Detect(dir string) string { return detectWithin(dir, 180*time.Millisecond) }

// Diagnose allows a cold Git invocation more time outside the Hook path.
func Diagnose(dir string) string { return detectWithin(dir, 2*time.Second) }

func detectWithin(dir string, budget time.Duration) string {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return ""
	}
	defer root.Close()
	if _, err = root.Lstat(".git"); err != nil {
		return ""
	}
	mod := goModule.FindSubmatch(bounded(root, "go.mod"))
	if mod == nil {
		return ""
	}
	hits := 0
	for app, want := range entryDigest {
		b := bounded(root, "apps/"+app+"/"+app+".go")
		if len(b) == 0 {
			continue
		}
		b = bytes.ReplaceAll(bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")), mod[1], []byte("{module}"))
		if fmt.Sprintf("%x", sha256.Sum256(b)) == want {
			hits++
		}
	}
	if hits >= 3 {
		return fmt.Sprintf("entrypoints:%d/6", hits)
	}
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "--no-replace-objects", "-C", dir, "merge-base", "--is-ancestor", ancestor, "HEAD")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "GIT_NO_LAZY_FETCH=1", "GIT_OPTIONAL_LOCKS=0", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
	if cmd.Run() == nil {
		return "git-history"
	}
	return ""
}

const externalSchema = `CREATE TABLE IF NOT EXISTS external_projects(location TEXT PRIMARY KEY,project TEXT UNIQUE);`

// External stores identity outside the checkout. The directory identity
// survives a same-volume rename, while clones get independent partitions.
func External(db *sql.DB, dir string, create bool) (Identity, error) {
	p := Identity{Path: dir, Template: Family}
	info, err := os.Stat(filepath.Join(dir, ".git"))
	if err != nil {
		return p, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return p, errors.New("no filesystem identity")
	}
	token := fmt.Sprintf("%d/%d", st.Dev, st.Ino) + birthToken(st)
	tx, err := db.Begin()
	if err != nil {
		return p, err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(externalSchema); err != nil {
		return p, err
	}
	err = tx.QueryRow("SELECT project FROM external_projects WHERE location=?", token).Scan(&p.Key)
	if err == sql.ErrNoRows {
		if !create {
			return p, err
		}
		p.Key = "project:" + uuid.NewString()
		if _, err = tx.Exec("INSERT INTO external_projects VALUES(?,?)", token, p.Key); err != nil {
			return p, err
		}
		if _, err = tx.Exec("INSERT INTO projects VALUES(?,1)", p.Key); err != nil {
			return p, err
		}
	} else if err != nil {
		return p, err
	}
	if _, err = tx.Exec("INSERT INTO identities(project,path,template)VALUES(?,?,?) ON CONFLICT(project) DO UPDATE SET path=excluded.path", p.Key, dir, Family); err != nil {
		return p, err
	}
	return p, tx.Commit()
}

// Existing legacy projects keep their rules, guard approvals and audit history.
func ExtensionIdentity(db *sql.DB, dir string, create bool) (Identity, error) {
	file, err := marker(dir)
	if err != nil {
		return Identity{}, err
	}
	id, err := readID(file)
	if err != nil {
		return Identity{}, err
	}
	if strings.HasPrefix(id, "project:") {
		var saved string
		er := db.QueryRow("SELECT path FROM identities WHERE project=? AND template=?", id, Family).Scan(&saved)
		if er == nil && saved == dir {
			return Identity{Key: id, Path: dir, Template: Family}, nil
		}
		if er != nil && er != sql.ErrNoRows {
			return Identity{}, er
		}
	}
	return External(db, dir, create)
}
