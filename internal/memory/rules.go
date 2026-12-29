// Package memory stores only normalized engineering facts, never prompt text.
package memory

import (
	"regexp"
	"strings"
)

// Rule contains vetted text. Never interpolate user or repository content.
type Rule struct {
	Key, Advice         string
	Trigger, Correction *regexp.Regexp
}

var catalog = []Rule{
	{"go.retest_after_fix", "自动修复改动 Go 文件后，重新运行受影响包的测试。", regexp.MustCompile("lint|gofmt|自动修复"), nil},
	{"retry.idempotency", "可重试操作存在外部副作用时，验证幂等性与重复执行结果。", regexp.MustCompile("重试|重投|重复消费|重复执行|重复投递|异步任务"), nil},
	{"contract.verify_consumers", "修改接口契约时，识别并验证受影响的调用方，列出已测与未测范围。",
		regexp.MustCompile("rpc|proto(buf)?|接口|契约|api|grpc"),
		regexp.MustCompile("(rpc|proto(buf)?|接口|契约|api).*(检查|测试|验证|覆盖|回归).*(调用方|客户端|消费者)")},
	{"generated.edit_source", "修改生成文件前先改源定义，再按项目规范重新生成，避免直接手改生成文件。",
		regexp.MustCompile("生成(代码|文件)|接口|proto|rpc|api|gen[.]go"),
		regexp.MustCompile("(生成文件|生成代码|源定义).*(先改|先修改|重新生成|再生成)")},
}
var change = regexp.MustCompile("改|变更|加|增|删除|扩展|调整|实现|更新|重构|开发|添加|change|update|add|remove")

// transient permits one-turn reminders without changing durable preferences.
var transient = regexp.MustCompile("这次|本次|暂时|临时")
var ignore = regexp.MustCompile("引用|转述|只讨论|仅分析|示例|比如|不要提醒|别提醒|禁止提醒|不提醒|[「」“”]|全局|所有项目|其他项目|跨项目|不用|无需|不必|不需要|不要检查|不要测试|不要验证|取消|忽略|除非|仅当|如果|例如|举例|假设|翻译|解释|咨询|为什么|为何|是否|怎么|如何|文档|[?？]|\x60\x60\x60")
var explicit = regexp.MustCompile("^(请)?(纠正[：:,， ]*)?(请)?(记住|以后|今后|在本项目中以后|本项目以后)")
var override = regexp.MustCompile("不再|不要|禁止|跳过|无需|不应|不用|别|只需|仅需|不允许|不改|不检查|不测试|不验证|不能|并非|而非|避免|不必|不对|不做|不包含|不想|不可以|不.*(检查|测试|验证|覆盖|回归)")

// Match separates persistent corrections from recall. Ambiguity never writes a rule.
func Match(prompt string) (learn string, hits []Rule) {
	p := strings.ToLower(strings.TrimSpace(prompt))
	p = strings.NewReplacer("禁止调用工具", "", "不要调用工具", "", "不要修改文件", "").Replace(p)
	if strings.HasPrefix(p, "\x60") && strings.Count(p, "\x60") == 2 {
		p = strings.TrimSpace(strings.Trim(p, "\x60"))
	}
	if len(p) > 4096 || ignore.MatchString(p) {
		return
	}
	if explicit.MatchString(p) {
		if transient.MatchString(p) {
			return
		}
		if strings.ContainsAny(p, "\n；;「」“”\"") || strings.Contains(strings.TrimRight(p, "。"), "。") {
			return
		}
		for _, r := range catalog {
			if r.Correction != nil && r.Correction.MatchString(p) {
				if r.Key == "contract.verify_consumers" && !change.MatchString(p) {
					return "", nil
				}
				q := p
				if r.Key == "generated.edit_source" {
					q = strings.NewReplacer("不要直接修改生成文件", "", "不要手改生成文件", "", "禁止直接修改生成文件", "").Replace(q)
				}
				if learn != "" || override.MatchString(q) || strings.ContainsAny(q, "不无") {
					return "", nil
				}
				learn = r.Key
			}
		}
		return
	}
	if strings.HasPrefix(p, "纠正") || !change.MatchString(p) || override.MatchString(p) {
		return
	}
	for _, r := range catalog {
		if r.Trigger.MatchString(p) {
			hits = append(hits, r)
		}
	}
	return
}
