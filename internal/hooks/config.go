// Package hooks adapts Codex JSON events and project configuration.
package hooks

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var Names = []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "PostModelRequest", "Stop"}

// Root isolates nested Git repositories and resolves aliases before matching.
func Root(dir string) (string, error) {
	if !filepath.IsAbs(dir) {
		return "", errors.New("absolute cwd required")
	}
	p, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	for ; p != filepath.Dir(p); p = filepath.Dir(p) {
		if _, err := os.Stat(filepath.Join(p, ".git")); err == nil {
			return p, nil
		}
	}
	return "", errors.New("not a Git project")
}

type object = map[string]any

// Configure merges just our exact handler. Unknown settings and other commands survive.
func Configure(root, exe string, remove, write bool) (int, error) {
	return configure(filepath.Join(root, ".codex"), handler(exe), remove, write)
}

func ConfigureUser(dir, exe string, remove, write bool) (int, error) {
	return configure(dir, handler(exe)+" --family", remove, write)
}
func configure(dir, cmd string, remove, write bool) (int, error) {
	path := filepath.Join(dir, "hooks.json")
	for _, p := range []string{dir, path} {
		if fi, err := os.Lstat(p); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			return 0, errors.New("refusing symlink")
		}
	}
	doc := object{}
	data, err := os.ReadFile(path)
	if err == nil {
		if json.Unmarshal(data, &doc) != nil || doc == nil {
			return 0, errors.New("invalid hooks.json")
		}
	} else if !os.IsNotExist(err) {
		return 0, err
	}
	if _, ok := doc["hooks"]; !ok {
		doc["hooks"] = object{}
	}
	groups, ok := doc["hooks"].(object)
	if !ok {
		return 0, errors.New("invalid hooks section")
	}

	found := 0
	changed := false
	for _, name := range Names {
		arr, ok := groups[name].([]any)
		if !ok && groups[name] != nil {
			return 0, fmt.Errorf("invalid group %s", name)
		}
		var next []any
		seen := false
		for _, raw := range arr {
			group, _ := raw.(object)
			list, _ := group["hooks"].([]any)
			if len(group) == 1 && len(list) == 1 {
				h, _ := list[0].(object)
				if len(h) == 2 && h["type"] == "command" && h["command"] == cmd {
					seen = true
					if remove {
						changed = true
						continue
					}
				}
			}
			next = append(next, raw)
		}
		if seen {
			found++
		}
		if !remove && !seen {
			changed = true
			next = append(next, object{"hooks": []any{object{"type": "command", "command": cmd}}})
		}
		if len(next) > 0 {
			groups[name] = next
		} else if seen {
			delete(groups, name)
		}
	}
	if !write || !changed {
		return found, nil
	}
	if remove && len(groups) == 0 && len(doc) == 1 {
		return found, os.Remove(path)
	}
	buf, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return found, err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return found, err
	}
	f, err := os.CreateTemp(dir, ".harness-*")
	if err != nil {
		return found, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(append(buf, '\n'))
	closeErr := f.Close()
	if err != nil {
		return found, err
	}
	if closeErr != nil {
		return found, closeErr
	}
	return found, os.Rename(f.Name(), path)
}

func handler(exe string) string {
	return "'" + strings.ReplaceAll(filepath.Clean(exe), "'", "'\\''") + "' hook"
}
