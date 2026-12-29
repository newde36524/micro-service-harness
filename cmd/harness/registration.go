package main

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/newde36524/micro-service-harness/internal/check"
	"github.com/newde36524/micro-service-harness/internal/project"
)

func registration(db *sql.DB, cwd string, a []string) error {
	switch a[0] {
	case "projects":
		if len(a) == 1 {
			rows, err := db.Query("SELECT r.path,r.project,p.enabled FROM m12_paths r JOIN projects p ON p.root=r.project WHERE registered=1 ORDER BY path")
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var path, id string
				var enabled bool
				if err = rows.Scan(&path, &id, &enabled); err != nil {
					return err
				}
				fmt.Printf("%s enabled=%t %s\n", id, enabled, path)
			}
			return rows.Err()
		}
		if len(a) == 4 && a[1] == "move" {
			return project.Move(db, a[2], a[3])
		}
		if len(a) != 3 || (a[1] != "enable" && a[1] != "disable") {
			return errors.New("projects [enable PATH | disable PATH | move OLD NEW]")
		}
		a = a[1:]
	case "init":
		if len(a) != 2 || a[1] != "--apply" {
			return errors.New("init --apply")
		}
		a = []string{"register", cwd}
	case "uninstall":
		a = []string{"unregister"}
	}
	if len(a) > 2 {
		return errors.New("register [PATH] | unregister [PATH]")
	}
	var path string
	var err error
	if len(a) == 2 {
		path, err = project.Physical(a[1])
		if err != nil && a[0] == "unregister" && os.IsNotExist(err) {
			path, err = filepath.Abs(a[1])
		}
	} else {
		path, err = project.FindRoot(cwd)
		if err != nil || a[0] == "unregister" {
			if id, e := project.Lookup(db, cwd); e == nil {
				path, err = id.Path, nil
			}
		}
	}
	if err != nil {
		return err
	}
	if a[0] != "register" {
		return project.Set(db, path, a[0])
	}
	p, err := project.Register(db, path)
	if err != nil {
		return err
	}
	fmt.Printf("registered=%s root=%s template=%s\n", p.Key, p.Path, p.Template)
	if _, er := os.Stat(filepath.Join(p.Path, "go.mod")); er == nil {
		if er = check.Refresh(db, p.Key, p.Path, false); er != nil {
			fmt.Fprintln(os.Stderr, "mapping unavailable:", er)
		}
	}
	return nil
}
