package memory

import (
	"database/sql"
	"fmt"
	"github.com/newde36524/micro-service-harness/internal/induction"
	"strings"
)

const graphSchema = `
CREATE TABLE IF NOT EXISTS m73_reviews(id INTEGER PRIMARY KEY,root TEXT,rule TEXT,version INTEGER,spec TEXT,action TEXT,created INTEGER DEFAULT(unixepoch()));
CREATE INDEX IF NOT EXISTS m73_latest ON m73_reviews(root,rule,id);
CREATE TABLE IF NOT EXISTS m72_reviews(id INTEGER PRIMARY KEY,root TEXT,rule TEXT,version INTEGER,spec TEXT,action TEXT,created INTEGER DEFAULT(unixepoch()));
CREATE INDEX IF NOT EXISTS m72_latest ON m72_reviews(root,rule,id);
`
const coreInfra = "core.infra"

var forbidInfra = rx("(核心|领域).{0,12}(不得|禁止|不应|不能|避免|不要).{0,8}(依赖|引入|导入).{0,8}基础设施")

func graphCondition(topic, advice string) condition {
	if strings.Contains(advice, "直接") && !strings.Contains(advice, "间接") && topic != "事务" {
		return condition{}
	}
	switch opportunityFamily(topic, advice) {
	case transactionEffect:
		return condition{spec: "go.graph.commit.v1", fix: "检测到经辅助函数先通知再提交。保留已有辅助函数和签名，先提交，失败时原样返回错误且不通知，成功后通知一次并返回 nil。"}
	case handlerSQL, domainSQL:
		if strings.Contains(advice, "仅禁止直接") || strings.Contains(advice, "允许间接") {
			return condition{}
		}
		return condition{spec: "go.graph." + opportunityFamily(topic, advice) + ".v1", fix: "检测到本模块的间接 database/sql 依赖。请移除当前文件到数据库的依赖路径，复用已有抽象并保持行为和包名。"}
	case coreInfra:
		return condition{spec: "go.graph.core.infra.v1", fix: "检测到领域核心经本模块依赖 infra 或 infrastructure。请从当前文件解除这条依赖，复用已有端口，保持行为和包名。"}
	}
	return condition{}
}

func graphSignal(family string, p changePair) bool {
	a, b := p.before, p.after
	switch family {
	case transactionEffect:
		return b.Wrapped == "early" && a.Wrapped != "early"
	case handlerSQL, domainSQL:
		layer := "handler"
		if family == domainSQL {
			layer = "core"
		}
		return b.Boundary == layer+"-clean" && b.SQLDepth > 1 && a.SQLDepth == 0
	case coreInfra:
		return strings.HasPrefix(b.Boundary, "core-") && b.InfraDepth > 0 && a.InfraDepth == 0
	}
	return false
}

func graphResult(spec string, before, after induction.Facts) string {
	if spec == "go.graph.commit.v1" {
		if before.Target == "" || before.Target != after.Target {
			return "unknown"
		}
		if after.Wrapped == "guarded" || after.Order == "guarded" {
			return "fixed"
		}
		if after.Wrapped == "early" || after.Order == "early" {
			return "failed"
		}
		return "unknown"
	}
	layer := "core"
	if spec == "go.graph.handler.sql.v1" {
		layer = "handler"
	}
	if !strings.HasPrefix(after.Boundary, layer+"-") {
		return "unknown"
	}
	if spec == "go.graph.core.infra.v1" {
		if after.InfraDepth > 0 {
			return "failed"
		}
	} else if after.SQLDepth > 0 || after.Boundary == layer+"-sql" {
		return "failed"
	}
	if before.Surface == "" || before.Surface != after.Surface {
		return "unknown"
	}
	if spec == "go.graph.core.infra.v1" && before.SQLDepth == 0 && before.Boundary == "core-clean" && (after.SQLDepth > 0 || after.Boundary == "core-sql") {
		return "unknown"
	}
	if !after.GraphComplete {
		return "unknown"
	}
	return "fixed"
}

func graphEvidence(family string, p changePair) string {
	b := p.after
	if family == transactionEffect {
		return fmt.Sprintf("graph:tx.effect:%d", b.WrapDepth)
	}
	if family == coreInfra {
		return fmt.Sprintf("graph:core.infra:%d", b.InfraDepth)
	}
	if b.SQLDepth > 1 {
		return fmt.Sprintf("graph:%s:%d", family, b.SQLDepth)
	}
	return ""
}

func (c lateCard) condition() condition {
	if c.reverse {
		return reverseCondition(c.topic, c.advice)
	}
	if c.graph {
		return graphCondition(c.topic, c.advice)
	}
	return compileCondition(c.topic, c.advice)
}

func reviewQuery(graph bool) string {
	if graph {
		return strings.ReplaceAll(guards, "m63_reviews", "m72_reviews")
	}
	return guards
}

func graphApproval(tx *sql.Tx, e Event, c lateCard) (int, error) {
	var id int
	q := `SELECT coalesce(max(id),0) FROM m72_reviews WHERE root=?1 AND rule=?2 AND version=?3 AND spec=?4 AND action='approve' AND id=(SELECT max(id) FROM m72_reviews WHERE root=?1 AND rule=?2)`
	if c.reverse {
		q = strings.ReplaceAll(q, "m72_reviews", "m73_reviews")
	}
	err := tx.QueryRow(q, e.Root, c.id, c.version, c.condition().spec).Scan(&id)
	return id, err
}

func reverseCondition(topic, advice string) condition {
	c := graphCondition(topic, advice)
	if c.spec == "" || opportunityFamily(topic, advice) == transactionEffect {
		return condition{}
	}
	c.spec = strings.Replace(c.spec, "go.graph.", "go.reverse.", 1)
	c.fix = "本轮下游改动影响了已有上游入口。仅消除刚编辑文件中新引入的违规依赖，保留包名、签名和原行为。不得删除或改动上游调用方。"
	return c
}

func reverseResult(spec string, before, after induction.Facts) string {
	family := strings.TrimSuffix(strings.TrimPrefix(spec, "go.reverse."), ".v1")
	a, b := before.Reverse[family], after.Reverse[family]
	if a.Depth == 0 || a.Witness == "" || b.Witness != a.Witness || b.Incomplete || before.Surface == "" || before.Surface != after.Surface {
		return "unknown"
	}
	if b.Depth > 0 {
		return "failed"
	}
	if b.Residual {
		return "unknown"
	}
	for k, v := range after.Reverse {
		if v.Depth > 0 && before.Reverse[k].Depth == 0 {
			return "unknown"
		}
	}
	return "fixed"
}

// A missing pre-edit graph must never turn a pre-existing violation
// into an automatic repair request.
func newReverseImpact(p changePair, family string) bool {
	a, b := p.before.Reverse[family], p.after.Reverse[family]
	return b.Depth > 0 && a.Depth == 0 && b.Witness != "" &&
		(p.before.Digest == "missing" || a.Witness == b.Witness && !a.Incomplete)
}
