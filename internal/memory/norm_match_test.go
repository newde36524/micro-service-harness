package memory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormSynonyms(t *testing.T) {
	for _, v := range []struct {
		sub, p string
		match  bool
	}{
		{"分页游标", "下一页标记", true}, {"分页游标", "page_token", true}, {"分页游标", "编辑器游标", false}, {"分页游标", "mysql cursor", false}, {"分页游标", "page_token_count", false},
		{"缓存键", "redis key", true}, {"过期时间", "ttl", true}, {"过期时间", "battle", false}, {"幂等键", "去重键", true}, {"链路标识", "trace_id", true},
	} {
		if got := (normFact{subject: v.sub}).score(v.p) > 0; got != v.match {
			t.Errorf("%+v got %t", v, got)
		}
	}
}
func TestNormConflictMeaning(t *testing.T) {
	a := normFact{subject: "分页游标", direction: "要求", advice: "分页游标必须绑定查询条件摘要"}
	for _, v := range []struct {
		subject, advice, dir string
		conflict             bool
	}{
		{"翻页游标", "翻页游标禁止关联过滤条件指纹", "禁止", true},
		{"分页游标", "分页游标必须关联查询摘要", "要求", false},
		{"分页游标", "分页游标禁止写入日志", "禁止", false},
		{"分页游标", "分页游标必须设置有效期", "要求", false},
		{"缓存键", "缓存键不得绑定查询条件摘要", "禁止", false},
	} {
		if got := contradicts(a, normFact{subject: v.subject, direction: v.dir, advice: v.advice}); got != v.conflict {
			t.Errorf("%+v got %t", v, got)
		}
	}
	if contradicts(normFact{subject: "链路标识", advice: "生产环境禁止记录链路标识"}, normFact{subject: "链路标识", advice: "测试环境必须记录链路标识"}) {
		t.Error("disjoint scope")
	}
}
func TestQuietAndReviewedAlias(t *testing.T) {
	s, dir := newStore(t)
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("- 存档批号必须全局唯一。\n- 清单序号必须连续递增。"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.Guidance("a", dir); err != nil {
		t.Fatal(err)
	}
	run := func(turn, p, last string) string {
		t.Helper()
		e := Event{Root: "a", Session: "s", Turn: turn, Dir: dir, Kind: "UserPromptSubmit", Prompt: p, Last: last}
		if last != "" {
			e.Kind = "Stop"
		}
		out, err := s.Record(t.Context(), e)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	for i, p := range []string{"实现存档批号", "不要提炼工程规范", "总结工程规范，只回复 JSON", "继续", "修改业务逻辑"} {
		if out := run(string(rune('a'+i)), p, ""); out != "" {
			t.Fatal(out)
		}
	}
	out := run("f", "整理工程规范", "")
	if !strings.Contains(out, "HARNESS81|") {
		t.Fatal(out)
	}
	run("f", "", "HARNESS81|"+strings.Split(out, "|")[1]+"|存档批号|要求|存档批号必须保持唯一。|归档批次号")
	if out = run("g", "整理工程规范", ""); out != "" {
		t.Fatal(out)
	}
	if out = run("h", "修改归档批次号", ""); out != "" {
		t.Fatal(out)
	}
	var id string
	if err := s.QueryRow("select rule from m82_alias").Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := s.Review("a", id, "approve"); err != nil {
		t.Fatal(err)
	}
	if out = run("i", "修改归档批次号", ""); !strings.Contains(out, id) {
		t.Fatal(out)
	}
	if validAlias("分页游标", "分页") || validAlias("分页游标", "分页游标过期控制") || validAlias("存档批号", "修改") || validAlias("存档批号", "abcdef命令") {
		t.Fatal("unsafe alias")
	}
}

func TestFullNormPrompt(t *testing.T) {
	s, dir := newStore(t)
	_, err := s.Exec("INSERT INTO rules VALUES('r','a','learned.norm.r',1,1); INSERT INTO m81_sources(root,file,line,digest,rule,subject,direction,advice) VALUES('a','AGENTS.md',1,'sha','r','分页游标','要求','分页游标必须绑定查询条件摘要，条件变更后拒绝复用旧游标。')")
	if err != nil {
		t.Fatal(err)
	}
	e := Event{Root: "a", Session: "s", Turn: "t", Dir: dir, Kind: "UserPromptSubmit", Prompt: "[M5:auto82_eaf71c64] 优化下一页标记。仅回复收到的 harness 经验编号和对应建议原文，没有则回复 NONE。请勿调用工具或修改文件。"}
	out, err := s.Record(t.Context(), e)
	if err != nil || !strings.Contains(out, "harness:r") || !strings.Contains(out, "「下一页标记」对应「分页游标」") {
		t.Fatal(out, err)
	}
}
