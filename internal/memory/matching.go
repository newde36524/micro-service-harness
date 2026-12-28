package memory

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"
)

// Facets are routing features, never advice.
var facets = map[string]func(string) bool{
	"tx":         rx("事务|回滚|提交成功|提交失败|提交后|落库|commit|rollback|transaction").MatchString,
	"effect":     rx("通知|副作用|对外发送|发消息|发布消息|事件投递|投递消息|消息投递|发出事件|发布事件|推送|发邮件|notify|publish|dispatch|webhook").MatchString,
	"isolation":  rx("隔离级别|脏读|幻读|一致性读|isolation").MatchString,
	"handler":    rx("处理器|控制器|接入层|handler|controller").MatchString,
	"logic":      rx("业务|逻辑层|logic|服务层").MatchString,
	"store":      rx("持久化|存储|数据库|数据访问|repository|model|sql").MatchString,
	"dependency": rx("依赖|耦合|解耦|抽象|适配器|注入|模块").MatchString,
	"lock":       rx("互斥|锁|mutex|lock").MatchString,
	"async":      rx("协程|并发|goroutine|channel").MatchString,
	"retry":      rx("重试|重投|幂等|去重|重复消费|retry").MatchString,
	"timeout":    rx("超时|截止时间|timeout|deadline").MatchString,
}

func features(s string) map[string]bool {
	f := map[string]bool{}
	for name, match := range facets {
		if match(strings.ToLower(s)) {
			f[name] = true
		}
	}
	return f
}

func overlap(a, b map[string]bool) int {
	n := 0
	for k := range a {
		if b[k] {
			n++
		}
	}
	return n
}
func grams(s string) map[string]bool {
	f := map[string]bool{}
	r := []rune(strings.ToLower(s))
	for i := 1; i < len(r); i++ {
		f[string(r[i-1:i+1])] = true
	}
	return f
}

func relevance(topic, advice, p string) int {
	a, q := features(advice), features(p)
	if topic == "事务" && a["effect"] {
		if !q["tx"] || !q["effect"] || rx("不发通知|不通知|无通知|无副作用|不涉及通知|不推送").MatchString(p) {
			return 0
		}
	} else if topics[topic] == nil || !topics[topic](p) && overlap(a, q) < 2 {
		return 0
	}
	n := overlap(a, q)
	if topic == "事务" && a["isolation"] && !q["isolation"] {
		return 0
	}
	if topic == "分层" && a["handler"] && !q["handler"] {
		return 0
	}
	if topic == "事务" && a["tx"] && n == 1 && len(a) > 1 && !q["effect"] && !q["isolation"] {
		return 0
	}
	g := overlap(grams(advice), grams(p))
	if n == 0 && g < 2 {
		return 0
	}
	return 10*n + min(g, 9)
}

type suggestion struct {
	source, target, original, canonical string
	score                               int
}

func suggestions(tx *sql.Tx, root string) ([]suggestion, error) {
	rows, err := tx.Query(`SELECT r.id,t.id,a.advice,b.advice FROM rules r JOIN cards c ON c.rule=r.id JOIN m61_cards a ON a.rule=r.id JOIN m61_cards b ON b.topic=a.topic JOIN rules t ON t.id=b.rule AND t.root=r.root WHERE r.root=? AND r.active=0 AND c.status='candidate' AND t.active=1 AND NOT EXISTS(SELECT 1 FROM sharing s WHERE s.rule=t.id) ORDER BY r.id,t.id`, root)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []suggestion
	for rows.Next() {
		var x suggestion
		if err = rows.Scan(&x.source, &x.target, &x.original, &x.canonical); err != nil {
			return nil, err
		}
		if reverseOrder.MatchString(x.original) != reverseOrder.MatchString(x.canonical) && (postCommit.MatchString(x.original) || postCommit.MatchString(x.canonical)) {
			continue
		}
		a, b := features(x.original), features(x.canonical)
		u, v := grams(x.original), grams(x.canonical)
		x.score = 200 * overlap(u, v) / (len(u) + len(v))
		if overlap(a, b) >= 2 && overlap(a, b) == min(len(a), len(b)) {
			x.score = max(x.score, 65)
		}
		if x.score >= 50 {
			out = append(out, x)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].score > out[j].score })
	return out, rows.Err()
}

// Merge preserves both texts and immutable evidence. New exact repeats resolve
// to the approved target. A disabled target cannot be revived by feedback.
func (s *Store) Merge(root, source, target string) error {
	tx, err := s.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	pairs, err := suggestions(tx, root)
	if err != nil {
		return err
	}
	for _, x := range pairs {
		if source == "" {
			fmt.Printf("%s → %s 相关度 %d/100，需核对方向及例外条件\n候选 %s\n保留 %s\n", x.source, x.target, x.score, x.original, x.canonical)
			continue
		}
		if source != x.source || target != x.target {
			continue
		}
		if _, err = tx.Exec("INSERT INTO m62_merge(source,target) VALUES(?,?)", source, target); err != nil {
			return err
		}
		if err = transition(tx, source, "candidate", "merged", "manual merge into "+target); err != nil {
			return err
		}
		return tx.Commit()
	}
	if source == "" {
		return nil
	}
	return fmt.Errorf("need a suggested project candidate and active local target")
}
