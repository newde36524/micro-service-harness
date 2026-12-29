package project

import (
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"
)

// Markers also bound lookup: a nested package must never inherit the parent's registration.
var markers = []string{"go.mod", "go.work", "package.json", "pyproject.toml", "requirements.txt", "Cargo.toml", "pom.xml", "build.gradle", "build.gradle.kts", "composer.json", "Gemfile", "mix.exs", "pubspec.yaml", "Package.swift", "CMakeLists.txt"}

type Stack struct {
	Language  string   `json:"language"`
	Framework string   `json:"framework"`
	Template  string   `json:"template"`
	Evidence  []string `json:"evidence"`
}

func (s Stack) hasModule() bool { return slices.Contains(s.Evidence, "go.mod") }

// Detect inspects bounded manifests without invoking package managers or project scripts.
func Detect(dir string) (Stack, error) {
	s := Stack{Evidence: []string{}}
	fs, err := os.OpenRoot(dir)
	if err != nil {
		return s, err
	}
	defer fs.Close()
	exists := func(name string) bool {
		for prefix, rest, ok := strings.Cut(name, "/"); ok; {
			d, err := fs.Lstat(prefix)
			if err != nil || !d.IsDir() {
				return false
			}
			next, remaining, more := strings.Cut(rest, "/")
			prefix, rest, ok = prefix+"/"+next, remaining, more
		}
		f, e := fs.Lstat(name)
		return e == nil && f.Mode().IsRegular()
	}
	read := func(name string) []byte {
		if !exists(name) {
			return nil
		}
		f, e := fs.Open(name)
		if e != nil {
			return nil
		}
		defer f.Close()
		b, e := io.ReadAll(io.LimitReader(f, 1<<20+1))
		if e != nil || len(b) > 1<<20 {
			return nil
		}
		return b
	}
	langs := map[string]string{"go.mod": "go", "go.work": "go", "package.json": "javascript", "pyproject.toml": "python", "requirements.txt": "python", "Cargo.toml": "rust", "pom.xml": "java", "build.gradle": "jvm", "build.gradle.kts": "jvm", "composer.json": "php", "Gemfile": "ruby", "mix.exs": "elixir", "pubspec.yaml": "dart", "Package.swift": "swift", "CMakeLists.txt": "c-cpp"}
	for _, m := range markers {
		if !exists(m) {
			continue
		}
		s.Evidence = append(s.Evidence, m)
		if s.Language != "" && s.Language != langs[m] {
			s.Language = "mixed"
		} else {
			s.Language = langs[m]
		}
	}
	switch s.Language {
	case "go":
		mod, e := modfile.ParseLax("go.mod", read("go.mod"), nil)
		if e != nil || mod.Module == nil {
			if exists("go.mod") {
				s.Language = ""
			}
			break
		}
		deps := map[string]bool{}
		for _, d := range mod.Require {
			if !d.Indirect {
				deps[d.Mod.Path] = true
			}
		}
		if deps["github.com/zeromicro/go-zero"] {
			s.Framework = "go-zero"
			s.Evidence = append(s.Evidence, "github.com/zeromicro/go-zero")
			paths := []string{"apps/admin/admin.go", "apps/client/client.go", "apps/job/job.go", "apps/sys/sys.go", "apps/sys/proto/sys.proto", "apps/scheduler/scheduler.go"}
			count := 0
			for _, p := range paths {
				if exists(p) {
					count++
					s.Evidence = append(s.Evidence, p)
				}
			}
			if count >= 5 && deps["github.com/hibiken/asynq"] && deps["google.golang.org/grpc"] && exists(paths[4]) {
				s.Template = Family
				s.Evidence = append(s.Evidence, "github.com/hibiken/asynq", "google.golang.org/grpc")
			}
		} else if deps["github.com/gin-gonic/gin"] {
			s.Framework = "gin"
			s.Evidence = append(s.Evidence, "github.com/gin-gonic/gin")
		}
	case "javascript":
		var pkg struct {
			Dependencies    map[string]string
			DevDependencies map[string]string
		}
		if data := read("package.json"); !strings.HasPrefix(strings.TrimSpace(string(data)), "{") || json.Unmarshal(data, &pkg) != nil {
			s.Language = ""
			break
		}
		if exists("tsconfig.json") {
			s.Language = "typescript"
			s.Evidence = append(s.Evidence, "tsconfig.json")
		}
		for _, dep := range []string{"next", "nuxt", "@nestjs/core", "express", "vue", "react", "svelte"} {
			if pkg.Dependencies[dep] != "" || pkg.DevDependencies[dep] != "" {
				s.Framework = dep
				s.Evidence = append(s.Evidence, dep)
				break
			}
		}
	case "python":
		for _, line := range strings.Split(string(read("requirements.txt")), "\n") {
			name := strings.FieldsFunc(strings.ToLower(strings.TrimSpace(line)), func(r rune) bool { return strings.ContainsRune(" <>=!~[;", r) })
			if len(name) > 0 && (name[0] == "django" || name[0] == "fastapi" || name[0] == "flask") {
				s.Framework = name[0]
				s.Evidence = append(s.Evidence, name[0])
				break
			}
		}
	}
	if s.Language == "mixed" {
		s.Language = ""
	}
	return s, nil
}

func bind(tx *sql.Tx, p Identity, s Stack) error {
	res, err := tx.Exec("UPDATE identities SET template=? WHERE project=? AND path=?", s.Template, p.Key, p.Path)
	if err != nil {
		return err
	}
	if n, e := res.RowsAffected(); e != nil || n != 1 {
		return ErrUnregistered
	}
	_, err = tx.Exec("INSERT INTO m13_stack(project,language,framework) VALUES(?,?,?) ON CONFLICT(project) DO UPDATE SET language=excluded.language,framework=excluded.framework", p.Key, s.Language, s.Framework)
	return err
}

// Refresh old M12 bindings before any user-facing recall. No writes on the hot path.
func refresh(db *sql.DB, p Identity) (Identity, error) {
	s, err := Detect(p.Path)
	if err != nil {
		return Identity{}, err
	}
	p.GoModule = s.hasModule()
	var lang, fw string
	err = db.QueryRow("SELECT language,framework FROM m13_stack WHERE project=?", p.Key).Scan(&lang, &fw)
	if err == nil && lang == s.Language && fw == s.Framework && p.Template == s.Template {
		return p, nil
	}
	if err != nil && err != sql.ErrNoRows {
		return Identity{}, err
	}
	tx, err := db.Begin()
	if err != nil {
		return Identity{}, err
	}
	defer tx.Rollback()
	if err = bind(tx, p, s); err != nil {
		return Identity{}, err
	}
	p.Template = s.Template
	return p, tx.Commit()
}
