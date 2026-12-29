package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/newde36524/micro-service-harness/internal/hooks"
	"github.com/newde36524/micro-service-harness/internal/project"
)

func codexDir(home string) string {
	if d := os.Getenv("CODEX_HOME"); d != "" {
		return d
	}
	return filepath.Join(home, ".codex")
}
func paused(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "paused"))
	return !os.IsNotExist(err)
}
func extension(dir, home string, args []string) error {
	if len(args) != 1 {
		return errors.New("extension install|on|off|status|uninstall|detect")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if args[0] == "detect" {
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		root, err := hooks.Root(cwd)
		if err != nil {
			return err
		}
		evidence := project.Diagnose(root)
		if evidence == "" {
			fmt.Println("unrelated")
			return nil
		}
		fmt.Println(project.Family, evidence)
		return nil
	}
	if args[0] != "status" {
		if err = os.MkdirAll(dir, 0700); err != nil {
			return err
		}
	}
	pause := filepath.Join(dir, "paused")
	switch args[0] {
	case "install", "uninstall":
		remove := args[0] == "uninstall"
		if _, err = hooks.ConfigureUser(codexDir(home), exe, remove, true); err != nil {
			return err
		}
		if remove {
			return nil
		}
		fmt.Println("请在 Codex /hooks 审核用户级 Hook。")
		fallthrough
	case "on":
		if err = os.Remove(pause); err != nil && !os.IsNotExist(err) {
			return err
		}
	case "off":
		if err = os.WriteFile(pause, []byte("paused\n"), 0600); err != nil {
			return err
		}
	case "status":
	default:
		return errors.New("extension install|on|off|status|uninstall|detect")
	}
	n, err := hooks.ConfigureUser(codexDir(home), exe, false, false)
	if err == nil {
		fmt.Printf("user_hooks=%d/6 paused=%t\n", n, paused(dir))
	}
	return err
}
