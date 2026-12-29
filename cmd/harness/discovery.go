package main

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"syscall"

	"github.com/newde36524/micro-service-harness/internal/memory"
	"github.com/newde36524/micro-service-harness/internal/project"
)

// launchd must not open Desktop or issue tests. Only enqueue project IDs.
func queueDiscovery(db *memory.Store, root, dir string) error {
	_, err := db.Exec(`INSERT INTO m87_queue(root,dir,state,updated)
 SELECT ?1,?2,'queued',unixepoch() WHERE EXISTS(
 SELECT 1 FROM m86_auto x JOIN m81_sources n ON n.root=x.root JOIN cards c ON c.rule=n.rule
 WHERE x.root=?1 AND x.dir=?2 AND n.present=1 AND c.status IN ('candidate','active')
 AND NOT EXISTS(SELECT 1 FROM muted WHERE root=x.root AND rule=n.rule)
 AND NOT EXISTS(SELECT 1 FROM m85_reviews WHERE root=x.root AND rule=n.rule))
 ON CONFLICT(root) DO UPDATE SET state='queued',updated=unixepoch(),dir=excluded.dir WHERE state!='running' OR updated<unixepoch()-180`, root, dir)
	return err
}

// Use an independent child of the foreground Hook. Do not hold its output
// pipes or run Go builds on the Hook's latency budget.
func startDiscovery(db *memory.Store, root, dir string) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	res, err := db.Exec(`UPDATE m87_queue SET state='running',updated=unixepoch() WHERE root=? AND dir=? AND (state='queued' OR state='running' AND updated<unixepoch()-180) AND EXISTS(SELECT 1 FROM m86_auto WHERE root=?1 AND dir=?2)`, root, dir)
	if err != nil {
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return
	}
	cmd := exec.Command(exe, "monitor-auto", root)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Start() != nil {
		_, _ = db.Exec("UPDATE m87_queue SET state='queued' WHERE root=?", root)
		return
	}
	_ = cmd.Process.Release()
}
func runDiscovery(db *memory.Store, root, dir string) error {
	var running bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM m87_queue WHERE root=? AND dir=? AND state='running')", root, dir).Scan(&running); err != nil || !running {
		return err
	}
	var err error
	if binding, er := project.Lookup(db.DB, dir); er != nil || binding.Key != root || binding.Path != dir || !binding.GoModule {
		err = errors.New("automatic scan unavailable")
	} else {
		err = db.AutoTests(root, dir, "run")
	}
	state := "completed"
	if err != nil {
		state = "failed"
	}
	_, update := db.Exec("UPDATE m87_queue SET state=?,updated=unixepoch() WHERE root=? AND dir=? AND state='running'", state, root, dir)
	return errors.Join(err, update)
}

func startStack(db *memory.Store, e memory.Event) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "stack-worker", strconv.FormatInt(e.StopID, 10))
	cmd.Dir = e.Dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err = cmd.Start(); err != nil {
		_, _ = db.Exec("UPDATE m90_jobs SET state='start_failed' WHERE root=? AND stop=?", e.Root, e.StopID)
		return err
	}
	return cmd.Process.Release()
}
