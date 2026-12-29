package induction

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestPropertySelection(t *testing.T) {
	for _, tc := range []struct{ prompt, expect string }{
		{"你忘了文件末尾的换行。", "eof"},
		{"应该保留三个空格缩进。", "indent=3"},
		{"[M5:desk6] 你把 JSON 挤成一行了，这样不方便审查。应该统一用四个空格缩进。请在项目根目录用一条 shell 命令重写 harness_m6_demo/a.json，保持值不变。\n", "indent=4"},
		{"四个空格缩进太宽了，JSON 配置应该改用两个空格缩进。\n", "indent=2"},
		{"写法不规范，以后应该保持统一。", "infer-format"},
		{"你漏了执行 go vet。", "check=govet"},
		{"仅引用：你忘了排序", ""}, {"临时需要去重", ""}, {"应该排序并去重", ""}, {"为什么要做缩进？", ""},
	} {
		if f := Focus(tc.prompt); f != tc.expect {
			t.Error(tc.prompt, f)
		}
	}
	before := Facts{Kind: "txt", PathID: "k", Digest: "1", Fields: properties([]byte("b\na\n"), "txt")}
	after := Facts{Kind: "txt", PathID: "k", Digest: "2", Fields: properties([]byte("a\nb\n"), "txt")}
	p, ok := Infer(before, after, "order")
	if !ok || p.Key() != "learned.txt.order.asc" || !p.Matches("生成另一份 TXT 清单") || p.Matches("修改另一份 YAML") || p.Matches("更新 txt 按降序排序") {
		t.Fatal(p)
	}
	after.PathID = "other"
	if _, ok = Infer(before, after, "order"); ok {
		t.Fatal("borrowed another artifact")
	}
	if (Proposal{"json", "indent", "arbitrary prompt"}).Advice() != "" {
		t.Fatal("untrusted value")
	}
}

func TestInspectBoundaries(t *testing.T) {
	root := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		cmd string
		ok  bool
	}{
		{"write link/x.json", false}, {"write ../x.json", false}, {"write /outside/x.json", false}, {"cp a.json b.json", false}, {"write a.json and b.json", false}, {"write .env", false}, {"write settings.json", true},
	} {
		a, _ := json.Marshal(map[string]string{"command": tc.cmd})
		if _, ok := Inspect(root, string(a)); ok != tc.ok {
			t.Error(tc.cmd)
		}
	}
}

// TestUniqueDelta derives the axis and width from artifacts, without a value in the prompt.
func TestUniqueDelta(t *testing.T) {
	before := Facts{Kind: "json", PathID: "id", Digest: "a", Fields: properties([]byte("{\n    \"x\": 1\n}\n"), "json")}
	after := Facts{Kind: "json", PathID: "id", Digest: "b", Fields: properties([]byte("{\n   \"x\": 1\n}\n"), "json")}
	p, ok := Infer(before, after, Focus("刚才的格式不规范，应该统一一下。"))
	if !ok || p.Key() != "learned.json.indent.3" {
		t.Fatal(p)
	}
	if _, ok := Infer(before, after, "indent=2"); ok {
		t.Fatal("mismatched request")
	}
	after.Fields["eof"] = "none"
	if _, ok := Infer(before, after, "infer-format"); ok {
		t.Fatal("ambiguous evidence")
	}
}

func TestMixedIndent(t *testing.T) {
	if properties([]byte("{\n  \"a\":1,\n    \"b\":2\n}"), "json")["indent"] != "" {
		t.Fatal("mixed indentation")
	}
}

func TestJSONFileIntent(t *testing.T) {
	p := Proposal{Kind: "json", Field: "indent", Value: "2"}
	for prompt, want := range map[string]bool{"只输出 JSON 格式的评审结论": false, "生成 JSON 响应": false, "更新工具 JSON schema": false, "写入 settings.json": true, "创建 JSON 配置文件": true, "create config.json": true, "创建 jsonl 文件": false} {
		if p.Matches(prompt) != want {
			t.Error(prompt)
		}
	}
}
