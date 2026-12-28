package memory

import (
	"database/sql"
	"errors"
	"sort"
	"strings"
	"unicode/utf8"
)

// Specific technical phrases only. A bare "cursor", "token" or "key" is ambiguous.
var normConcepts = []struct {
	canonical string
	aliases   []string
}{
	{"分页游标", []string{"分页游标", "游标分页", "翻页游标", "下一页标记", "续页标记", "分页标记", "翻页令牌", "续页令牌", "page cursor", "pagination cursor", "nextpagetoken", "page token", "next page token", "page_token", "next_page_token"}},
	{"缓存键", []string{"缓存键", "缓存key", "缓存 key", "redis key", "redis键", "redis 键", "cache key"}},
	{"过期时间", []string{"过期时间", "有效期", "过期时长", "ttl"}},
	{"查询条件", []string{"查询条件", "筛选条件", "过滤条件", "检索条件"}},
	{"调用方", []string{"调用方", "调用端", "调用者", "消费端"}},
	{"幂等键", []string{"幂等键", "幂等标识", "防重键", "去重键", "idempotency key"}},
	{"事务提交", []string{"事务提交", "提交事务", "transaction commit"}},
	{"链路标识", []string{"链路标识", "追踪标识", "追踪编号", "traceid", "trace id", "trace_id"}},
	{"批量查询", []string{"批量查询", "批量读取", "批量查库", "批量检索"}},
}

func wordByte(b byte) bool { return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '_' }
func containsTerm(text, term string) bool {
	if term == "" {
		return false
	}
	for off := 0; off < len(text); {
		i := strings.Index(text[off:], term)
		if i < 0 {
			return false
		}
		i += off
		end := i + len(term)
		if (i == 0 || !wordByte(term[0]) || !wordByte(text[i-1])) && (end == len(text) || !wordByte(term[len(term)-1]) || !wordByte(text[end])) {
			return true
		}
		off = end
	}
	return false
}

func concept(text string) string {
	text = strings.ToLower(text)
	for _, group := range normConcepts {
		for _, alias := range group.aliases {
			if containsTerm(text, alias) {
				return group.canonical
			}
		}
	}
	return ""
}

type normFact struct{ subject, advice, direction, alias string }

func (n normFact) score(p string) int { k, _ := n.match(p); return k }
func (n normFact) match(p string) (int, string) {
	name := strings.ToLower(n.subject)
	if containsTerm(p, name) {
		return 3, name
	}
	if containsTerm(p, strings.ToLower(n.alias)) {
		return 2, n.alias
	}
	c := concept(name)
	if c == "" && utf8.RuneCountInString(name) <= 3 {
		// Codex sometimes shortens a phrase to its final noun.
		for _, g := range normConcepts {
			if strings.Contains(g.canonical, name) && strings.Contains(n.advice, g.canonical) {
				c = g.canonical
				break
			}
		}
	}
	for _, g := range normConcepts {
		if g.canonical == c {
			for _, a := range g.aliases {
				if containsTerm(p, a) {
					return 1, a
				}
			}
		}
	}
	return 0, ""
}

var negativeNorm = rx("禁止|不得|不可|不允许|严禁|不应|避免|不要")
var actionGroup = [][]string{
	{"绑定", "关联", "绑定到", "绑定至"}, {"校验", "检查", "验证", "测试", "核验"}, {"摘要", "指纹", "哈希"},
	{"过期", "有效期", "超时", "ttl"}, {"签名", "验签"}, {"加密", "密文"}, {"明文", "原文"},
	{"记录", "打印", "日志"}, {"重试", "重投"}, {"通知", "发送", "发布"}, {"幂等", "去重"}, {"缓存", "存储", "保存"},
	{"修改", "改写", "编辑"}, {"回滚", "撤销"}, {"复用", "沿用", "重用"}, {"生成", "再生"},
}

func normDirection(n normFact) string {
	if n.direction != "" {
		return n.direction
	}
	if negativeNorm.MatchString(n.advice) {
		return "禁止"
	}
	return "要求"
}

func sharedAction(a, b string) bool {
	for _, g := range actionGroup {
		left, right := false, false
		for _, w := range g {
			left = left || strings.Contains(a, w)
			right = right || strings.Contains(b, w)
		}
		if left && right {
			return true
		}
	}
	// Preserve unknown actions when there is a shared phrase beyond the subject.
	strip := func(s string) []rune { return []rune(rxNormNoise.ReplaceAllString(s, " ")) }
	x := strip(a)
	y := string(strip(b))
	for i := 0; i+3 <= len(x); i++ {
		v := string(x[i : i+3])
		if !strings.Contains(v, " ") && strings.Contains(y, v) {
			return true
		}
	}
	return false
}

var rxNormNoise = rx("禁止|不得|必须|应该|需要|应当|不允许|严禁|[，。、；： ]")
var normScope = rx("生产环境|测试环境|开发环境|本地环境|线上环境|预发环境")

func contradicts(a, b normFact) bool {
	if normDirection(a) == normDirection(b) {
		return false
	}
	left, right := strings.ToLower(a.advice), strings.ToLower(b.advice)
	if a.score(right) == 0 && b.score(left) == 0 {
		return false
	}
	x, y := normScope.FindString(left), normScope.FindString(right)
	if x != "" && y != "" && strings.ReplaceAll(x, "线上", "生产") != strings.ReplaceAll(y, "线上", "生产") {
		return false
	}
	for _, term := range []string{a.subject, b.subject, a.alias, b.alias} {
		if term == "" {
			continue
		}
		left = strings.ReplaceAll(left, strings.ToLower(term), " ")
		right = strings.ReplaceAll(right, strings.ToLower(term), " ")
	}
	return sharedAction(left, right)
}

func normConflict(tx *sql.Tx, root, id string) (string, error) {
	var a normFact
	err := tx.QueryRow(`SELECT subject,advice,direction,coalesce(alias,'') FROM m81_sources LEFT JOIN m82_alias USING(rule) WHERE root=? AND rule=?`, root, id).Scan(&a.subject, &a.advice, &a.direction, &a.alias)
	if err != nil {
		return "", err
	}
	rows, err := tx.Query(visible+`SELECT v.id,coalesce(s.subject,''),coalesce(s.advice,c.advice),coalesce(s.direction,''),coalesce(m.alias,'')
 FROM visible v LEFT JOIN m81_sources s ON s.rule=v.id LEFT JOIN m61_cards c ON c.rule=v.id LEFT JOIN m82_alias m ON m.rule=v.id
 WHERE v.active=1 AND NOT v.muted AND v.id<>?2 AND (s.rule IS NOT NULL OR c.rule IS NOT NULL) ORDER BY v.priority,v.id`, root, id)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var b normFact
		var other string
		if err = rows.Scan(&other, &b.subject, &b.advice, &b.direction, &b.alias); err != nil {
			return "", err
		}
		if contradicts(a, b) {
			return other, nil
		}
	}
	if err = rows.Err(); err != nil {
		return "", err
	}
	for _, c := range catalog {
		if !contradicts(a, normFact{advice: c.Advice, direction: "要求"}) {
			continue
		}
		other, _, er := resolveRule(tx, root, c.Key)
		if !errors.Is(er, sql.ErrNoRows) {
			return other, er
		}
	}
	return "", nil
}

var normChange = rx("编写|创建|新建|补充|修复|优化|修正|支持|implement|fix |refactor|create ")

func normHits(tx *sql.Tx, e Event) ([]Rule, error) {
	p := accessLimit.ReplaceAllString(strings.ToLower(e.Prompt), "")
	p = strings.NewReplacer("不要改其他文件", "", "不读取其他文件", "", "不运行测试", "").Replace(p)
	if len(p) > 4096 || ignore.MatchString(p) || override.MatchString(p) || !change.MatchString(p) && !normChange.MatchString(p) {
		return nil, nil
	}
	rows, err := tx.Query(visible+`SELECT v.key,s.subject,s.advice,coalesce(m.alias,'') FROM visible v JOIN m81_sources s ON v.id=s.rule LEFT JOIN m82_alias m ON v.id=m.rule WHERE s.root=?1 AND s.present=1 AND active=1 AND NOT muted ORDER BY length(s.subject) DESC,v.key`, e.Root)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	scores := map[string]int{}
	var out []Rule
	for rows.Next() {
		var n normFact
		var key string
		if err = rows.Scan(&key, &n.subject, &n.advice, &n.alias); err != nil {
			return nil, err
		}
		if k, term := n.match(p); k > 0 && textOnly.MatchString(n.advice) && !unsafeText.MatchString(n.advice) {
			scores[key] = k
			if k < 3 {
				n.advice = "本项目中「" + term + "」对应「" + n.subject + "」。已审核经验：" + n.advice
			}
			out = append(out, Rule{Key: key, Advice: n.advice})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return scores[out[i].Key] > scores[out[j].Key] })
	return out, rows.Err()
}

var aliasForm = rx("^[一-龥A-Za-z][一-龥A-Za-z _]{1,23}$")
var broadAlias = rx("(?i)^(修改|全部|所有|接口|代码|文件|开发|功能|实现|更新|项目|查询|数据|请求|缓存|游标|测试|需求|系统|key|token|cursor|api|go|all|无|none)$")

func validAlias(subject, alias string) bool {
	return aliasForm.MatchString(alias) && len(strings.Fields(alias)) <= 4 && strings.TrimSpace(alias) == alias && !strings.Contains(strings.ToLower(subject), strings.ToLower(alias)) && !strings.Contains(strings.ToLower(alias), strings.ToLower(subject)) && !broadAlias.MatchString(alias) && !unsafeText.MatchString(alias) && !unsuitable.MatchString(alias)
}
