package memory

import (
	"strings"

	"github.com/newde36524/micro-service-harness/internal/induction"
)

// Only active, source-backed document rules join the existing direct check pipeline.
// No document text becomes an executable expression or a shell command.
const checkCards = `(SELECT rule,topic,advice FROM m61_cards UNION ALL
 SELECT n.rule,'doc:'||n.direction,n.advice FROM m81_sources n JOIN rules r ON r.id=n.rule AND r.root=n.root
 WHERE n.present=1 AND r.active=1 AND r.key='learned.norm.'||n.rule)`

const flowSpec = "go.validate-commit-notify.v1"

var validateFirst = rx("先.{0,6}(校验|验证).{0,10}提交|提交.{0,4}前.{0,8}(校验|验证)|(校验|验证).{0,8}(成功|通过).{0,8}提交")
var commitFirst = rx("提交.{0,5}成功.{0,8}通知|成功提交.{0,8}通知")
var oppositeFlow = rx("不应先校验|禁止先校验|不校验|不必校验|不返回错误|忽略错误|吞掉错误|包装错误|失败时也|成功后不得通知|成功后不通知|先通知|提前通知|先提交|提交前通知|失败也|仍要通知|失败仍|不用校验|无需校验|跳过|例外|除非|禁止通知|不能通知成功|不应提交成功|不通知成功")

const cursorSpec = "go.cursor-digest-match.v1"

var cursorBind = rx("(绑定|关联|核对|校验|验证|匹配|比对).{0,12}(条件|查询|筛选|过滤).{0,6}(摘要|指纹|哈希)")
var cursorReject = rx("拒绝|失效|不得复用|不可复用|不能复用|禁止复用|不允许复用|不得沿用|禁止沿用|不再沿用|作废")
var unsafeCursor = rx("无需绑定|不绑定|禁止绑定|不得绑定|不应绑定|无需校验|跳过|例外|除非|仍可复用|仍允许")

func docCondition(topic, a string) condition {
	if topic == "doc:要求" {
		if strings.Contains(a, "事务") && validateFirst.MatchString(a) && commitFirst.MatchString(a) && strings.Contains(a, "失败") && (strings.Contains(a, "原错误") || strings.Contains(a, "原样返回错误") || strings.Contains(a, "原始错误")) && !oppositeFlow.MatchString(a) {
			return condition{flowSpec, "invalid-flow-order", "validated-commit-notify", "业务校验、事务提交、通知的顺序或错误传递有误。保持函数签名和原有封装调用，先 validate，再 commit，各自用带初始化语句的 if 检查错误并原样返回。两步均成功后才调用 notify 一次并返回 nil。保留已有跨模块调用，不修改依赖。"}
		}

		// Never downgrade an ambiguous three-stage requirement to a previously
		// approved two-stage guard.
		if strings.Contains(a, "事务") && strings.Contains(a, "通知") && (validateFirst.MatchString(a) || oppositeFlow.MatchString(a)) {
			return condition{}
		}
		if concept(a) == "分页游标" && cursorBind.MatchString(a) && cursorReject.MatchString(a) && !unsafeCursor.MatchString(a) {
			return condition{cursorSpec, "cursor-accepts-mismatch", "cursor-compares-digests", "发现分页游标校验放行了不同摘要。保持函数签名，直接返回两个摘要相等的比较结果，不得恒定返回。"}
		}
		if strings.Contains(a, "事务") && strings.Contains(a, "通知") && strings.Contains(a, "失败") && strings.Contains(a, "错误") {
			return compileCondition("事务", a)
		}
	}
	if topic == "doc:禁止" && forbidSQL.MatchString(strings.ToLower(a)) {
		if features(a)["handler"] {
			return compileCondition("分层", a)
		}
		return compileCondition("架构", a)
	}
	return condition{}
}

func docVerdict(c condition, b, a induction.Facts) string {
	if a.Surface == "" || a.Code == "" || a.Code == b.Code {
		return "unknown"
	}
	switch c.spec {
	case flowSpec:
		if a.Flow != nil && a.Flow.Chain != "" {
			switch a.Flow.State {
			case "ordered":
				return "passed"
			case "early", "late-validation", "lost-commit-error", "lost-validation-error":
				return "failed"
			}
		}
	case cursorSpec:
		if a.Cursor == "equal" {
			return "passed"
		}
		if a.Cursor == "unconditional" || a.Cursor == "inverted" {
			return "failed"
		}
	case "go.commit-before-notify.v1":
		if a.Target != "" && a.Order == "guarded" {
			return "passed"
		}
		if a.Target != "" && a.Order == "early" {
			return "failed"
		}
	case "go.handler.no-direct-sql.v1", "go.core.no-direct-sql.v1":
		layer := strings.Split(c.spec, ".")[1]
		if a.Boundary == layer+"-clean" {
			return "passed"
		}
		if a.Boundary == layer+"-sql" {
			return "failed"
		}
	}
	return "unknown"
}

func docChanged(c condition, b, a induction.Facts) bool {
	if b.Digest == "missing" {
		return true
	}
	if b.Code == "" {
		return false
	}
	switch c.spec {
	case flowSpec:
		return a.Flow != nil && (b.Flow == nil || b.Flow.State != a.Flow.State)
	case cursorSpec:
		return a.Cursor != b.Cursor
	case "go.commit-before-notify.v1":
		return a.Order != b.Order
	default:
		return a.Boundary != b.Boundary
	}
}
