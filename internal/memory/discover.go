package memory

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"go/parser"
	"golang.org/x/mod/modfile"

	"io/fs"
	"os"
	"path"
	"sort"

	"strings"
)

// Discovery is static. Baseline execution is a separate step.
type testSuggestion struct {
	File, TestFile, Test, Call string
	Score                      int
	Chain, Assertions          []string
	Matched, Missing           []string
}
type discovery struct {
	Rule, Subject, Binding string
	Partial                bool
	Candidates             []testSuggestion
}
type testLink struct {
	file, testFile, name, call, domain, signals string
	chain, assertions                           []string
}
type topic struct{ label, words string }

var domains = []topic{
	{"扣款", "扣款|扣费|debit|charge"}, {"支付", "支付|payment|payorder"}, {"订单", "订单|order"}, {"库存", "库存|stock|inventory"}, {"退款", "退款|refund"}, {"风控", "风控|risk"}, {"用户", "用户|user"}, {"登录", "登录|login|signin"}, {"通知", "通知|notify|notification"}, {"缓存", "缓存|cache"}, {"权限", "权限|permission|authz"}, {"消息", "消息|message"}, {"账户", "账户|账号|account"},
}
var scenarios = []topic{
	{"并发", "并发|concurrent|parallel"}, {"幂等", "重复|只扣款一次|仅一次|幂等|duplicate|idempoten|once"}, {"回滚", "回滚|rollback"}, {"远程调用", "远程|rpc|remote"}, {"失败", "失败|拒绝|错误|异常|fail|reject|error|invalid"}, {"超时", "超时|timeout|deadline"}, {"重试", "重试|retry"}, {"取消", "取消|cancel"}, {"边界", "边界|boundary|limit"}, {"空值", "空值|为空|nil|empty"},
}

func (t topic) has(s string) bool {
	for _, w := range strings.Split(t.words, "|") {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

func discoverLinks(dir string) ([]testLink, bool, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, false, err
	}
	defer root.Close()
	tree := root.FS()
	g := newTestGraph()
	partial := false
	entries, remaining := 0, int64(32<<20)
	err = fs.WalkDir(tree, ".", func(d string, e fs.DirEntry, err error) error {
		entries++
		if entries > 30000 || remaining <= 0 {
			partial = true
			return fs.SkipAll
		}
		if err != nil {
			partial = true
			return nil
		}
		if !e.IsDir() {
			return nil
		}
		if d != "." && (strings.HasPrefix(e.Name(), ".") || strings.HasPrefix(e.Name(), "_") || e.Name() == "vendor" || e.Name() == "node_modules" || e.Name() == "testdata") {
			return fs.SkipDir
		}
		files, err := fs.ReadDir(tree, d)
		if err != nil {
			partial = true
			return fs.SkipDir
		}
		mod := g.modules[path.Dir(d)]
		for _, f := range files {
			if f.Name() == "go.mod" {
				info, er := f.Info()
				if er != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
					partial = true
					return fs.SkipDir
				}
				data, er := fs.ReadFile(tree, path.Join(d, "go.mod"))
				if er != nil {
					partial = true
					return fs.SkipDir
				}
				mod = moduleInfo{d, modfile.ModulePath(data)}
			}
		}
		g.modules[d] = mod
		for _, f := range files {
			p := path.Join(d, f.Name())
			if !strings.HasSuffix(p, ".go") {
				continue
			}
			info, er := f.Info()
			if er != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
				partial = true
				continue
			}
			remaining -= info.Size()
			if remaining < 0 {
				partial = true
				return fs.SkipAll
			}
			data, er := fs.ReadFile(tree, p)
			if er != nil {
				partial = true
				continue
			}
			a, er := parser.ParseFile(g.fs, p, data, parser.SkipObjectResolution)
			if er != nil {
				partial = true
				continue
			}
			g.add(mod, p, a)
		}
		return nil
	})
	links, truncated := g.find()
	return links, partial || truncated, err
}

func rankLinks(links []testLink, subject, alias, advice string) []testSuggestion {
	rule := strings.ToLower(subject + " " + alias + " " + advice)
	out := []testSuggestion{}
	for _, l := range links {
		if !runtimePath.MatchString(l.file) || !runtimePath.MatchString(l.testFile) {
			continue
		}
		s := testSuggestion{File: l.file, TestFile: l.testFile, Test: l.name, Call: l.call, Missing: []string{}, Chain: l.chain, Assertions: l.assertions}
		for _, w := range []string{subject, alias} {
			if w != "" && strings.Contains(l.domain, strings.ToLower(w)) {
				s.Matched = append(s.Matched, w)
				break
			}
		}
		for _, d := range domains {
			if d.has(rule) && d.has(l.domain) {
				s.Matched = append(s.Matched, d.label)
			}
		}
		if len(s.Matched) == 0 {
			continue
		}
		s.Score = 4
		for _, d := range scenarios {
			if d.has(rule) {
				if d.has(l.signals) {
					s.Matched = append(s.Matched, d.label)
					s.Score++
				} else {
					s.Missing = append(s.Missing, d.label)
				}
			}
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Test != b.Test {
			return a.Test < b.Test
		}
		if a.TestFile != b.TestFile {
			return a.TestFile < b.TestFile
		}
		return a.Call < b.Call
	})
	seen := map[string]bool{}
	top := out[:0]
	for _, s := range out {
		k := s.File + "#" + s.TestFile + "#" + s.Test
		if !seen[k] {
			seen[k] = true
			top = append(top, s)
			if len(top) == 3 {
				break
			}
		}
	}
	return top
}

func (s *Store) Discover(root, dir, filter string, machine bool) error {
	rows, err := s.Query(`SELECT DISTINCT r.id,n.subject,coalesce(a.alias,''),n.advice,n.file,n.line,n.digest,r.active FROM rules r JOIN projects p ON p.root=r.root AND p.enabled=1 JOIN m81_sources n ON n.root=r.root AND n.rule=r.id AND n.present=1 LEFT JOIN m82_alias a ON a.rule=r.id WHERE r.root=? AND (r.active=1 OR EXISTS(SELECT 1 FROM cards WHERE rule=r.id AND status='candidate')) AND (?='' OR r.id=?2) AND NOT EXISTS(SELECT 1 FROM muted WHERE root=r.root AND rule=r.id) ORDER BY r.id`, root, filter)
	if err != nil {
		return err
	}
	defer rows.Close()
	type rule struct {
		id, subject, alias, advice string
		src                        normSource
		active                     bool
	}
	var rules []rule
	for rows.Next() {
		var r rule
		if err = rows.Scan(&r.id, &r.subject, &r.alias, &r.advice, &r.src.file, &r.src.line, &r.src.digest, &r.active); err != nil {
			return err
		}
		rules = append(rules, r)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	report := []discovery{}
	if len(rules) > 0 {
		links, partial, err := discoverLinks(dir)
		if err != nil {
			return err
		}
		for _, r := range rules {
			item := discovery{r.id, r.subject, "unbound", partial, rankLinks(links, r.subject, r.alias, r.advice+" "+loadNorm(dir, r.src))}
			if !r.active {
				item.Binding = "candidate"
			}
			var file, suite, mode, name string
			err = s.QueryRow("SELECT v.file,v.suite,v.mode,v.name"+currentTest+" AND v.root=? AND v.rule=?", root, r.id).Scan(&file, &suite, &mode, &name)
			if err == nil {
				item.Binding = mode + " " + file + " " + name
				if b, e := s.reviewedBundle(root, r.id, dir, file, suite); e != nil || b.suite != suite {
					item.Binding = "stale " + item.Binding
				}
			} else if err != sql.ErrNoRows {
				return err
			}
			report = append(report, item)
		}
	}
	if machine {
		return json.NewEncoder(os.Stdout).Encode(report)
	}
	if len(report) == 0 {
		if filter == "" {
			fmt.Println("暂无可关联的项目文档经验")
		}
		return nil
	}
	fmt.Println("业务测试推荐 · 静态线索，未执行测试，不代表覆盖证明")
	for _, v := range report {
		fmt.Println(v.Rule, v.Subject, v.Binding)
		if v.Partial {
			fmt.Println("  扫描不完整，需人工核实")
		}
		if len(v.Candidates) == 0 {
			fmt.Println("  未找到可关联测试，检查覆盖或命名")
		}
		for _, c := range v.Candidates {
			fmt.Printf("  %s %s → %s %s · 命中 %v · 待核实场景 %v\n", c.TestFile, c.Test, c.File, c.Call, c.Matched, c.Missing)
			fmt.Println("    调用链", strings.Join(c.Chain, " → "), "断言线索", c.Assertions)
		}
	}
	return nil
}
