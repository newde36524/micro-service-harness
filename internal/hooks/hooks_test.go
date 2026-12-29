package hooks

import (
	"bytes"
	"encoding/json"
	"github.com/newde36524/micro-service-harness/internal/memory"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func project(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	p, err := Root(root)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReplay(t *testing.T) {
	root := project(t)
	data, err := os.ReadFile("../../testdata/replay/events.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	db, err := memory.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("INSERT INTO projects VALUES (?,1)", root); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var row object
		if err = json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatal(err)
		}
		row["cwd"] = root
		b, _ := json.Marshal(row)
		e, err := Decode(bytes.NewReader(b))
		if err != nil || e.Kind == "" || strings.Contains(e.Summary, "SECRET") {
			t.Fatal(e.Kind, err)
		}
		if e.Kind == "PostToolUse" && !strings.Contains(e.Summary, "exit=unknown") {
			t.Fatal(e.Summary)
		}
		msg, err := db.Record(t.Context(), e)
		if err != nil {
			t.Fatal(err)
		}
		if err = Reply(&buf, msg); err != nil {
			t.Fatal(err)
		}
	}
	if !json.Valid(buf.Bytes()) || !strings.Contains(buf.String(), "contract.verify_consumers") {
		t.Fatal(buf.String())
	}
}

func TestInstallUninstall(t *testing.T) {
	root := project(t)
	path := filepath.Join(root, ".codex", "hooks.json")
	if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	old := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo old"}]}]},"other":true}`
	if err := os.WriteFile(path, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	for i, want := range []int{0, 6, 6, 0} {
		n, err := Configure(root, "/a b/harness", i >= 2, true)
		if n != want || err != nil {
			t.Fatal(i, n, err)
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var want, got object
	if err = json.Unmarshal([]byte(old), &want); err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(b, &got); err != nil || !reflect.DeepEqual(want, got) {
		t.Fatal(string(b))
	}
}

func TestMissingFields(t *testing.T) {
	e, err := Decode(strings.NewReader(`{"session_id":"s","hook_event_name":"UserPromptSubmit"}`))
	if err != nil || e.Kind != "" {
		t.Fatal(e, err)
	}
	if _, err = Decode(strings.NewReader("{")); err == nil {
		t.Fatal("accepted malformed JSON")
	}
}
