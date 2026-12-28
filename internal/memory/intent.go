package memory

import (
	"regexp"
	"strings"
)

// Intent contains only controlled labels. Neither original wording nor business names leave the classifier.
type Intent struct {
	Key      string
	Signal   string
	Conflict bool
}

// Classifier converts a user utterance into a suggestion, never an executable instruction.
type Classifier interface{ Classify(string) Intent }
type Local struct{}

// pattern describes a missed action and what a user may request instead.
type pattern struct {
	key                                   string
	subject, desired, objection, opposite *regexp.Regexp
}

var rx = regexp.MustCompile
var implicitOnly = rx("又直接改|又手改|只测了?服务端|漏测|漏了调用方|直接改了?生成")
var patterns = []pattern{
	{"generated.edit_source", rx("生成的?(文件|代码|产物)|自动生成|[.]pb[.]go|_gen[.]go|源定义|生成物"), rx("改.{0,8}(源|定义|模板|proto)|重新生成|再生成|先动源|源定义.{0,6}(改|更新)"), rx("直接|手[动工]?改|只改|覆盖|跳过|漏|没动|没改|没更新"), rx("(不用|不要|无需|别|不该|不应该).{0,5}(改源|改定义|再生成|重新生成)|应该直接改生成|允许手改")},
	{"contract.verify_consumers", rx("调用[方端]|客户端|消费[方者]|下游|服务端|调用者"), rx("(调用[方端]|客户端|消费[方者]|下游).{0,12}(测|检|验|跑|覆盖|看|回归)|[测检验跑].{0,10}(调用[方端]|客户端|消费[方者]|下游)"), rx("只.{0,6}(服务端|提供方|server)|漏|忘|没|还差|光测|只跑"), rx("(调用方|客户端|下游).{0,5}(不用|无需|不需要|别测)|(?:不要|跳过|不用|无需|别).{0,6}(验证|测试|检查).{0,6}(调用方|客户端|下游)")},
	{"go.retest_after_fix", rx("lint|自动修复|格式化|gofmt"), rx("重.{0,3}(测|跑)|再.{0,5}(测|跑)|补.{0,4}测试|重新验证"), rx("没有|没|漏|忘|又|还|过期|不算"), rx("不用重|无需重|别再|不要再")},
	{"retry.idempotency", rx("重试|重投|重复消费|重复执行|重复发放"), rx("幂等|去重|防重"), rx("重复|漏|忘|没|又|多次"), rx("不用幂等|无需去重|不做幂等")},
}
var skipInput = rx("这次先|临时|暂时|举例|比如|示例|假设|翻译|转述|模拟|日志|引用|提示词|跨项目|所有项目|全局|仅限|业务规则|需求改|如果|假如|仅咨询|只讨论|测试用例描述|这句话|写一段|[「」“”‘’<>]|(?m)^\\s*>|\\[harness")
var complaint = rx("又|漏|忘|怎么|为什么|咋|只|光|没|还差|不对|不该|不能|不应该|不是|错了|应该|得先|应当|要先|别再|说过|重复|导致|而是|遗漏|缺少|还得|也得|也要|还要|需要补|少了|不算")
var directQuestion = rx("^(请问|能否|可以|是否|如何|怎样|要不要|能不能)|是什么|有必要|有什么|原因是|为什么要|怎么做|怎么改|怎么测|怎么验证|怎么生成|[吗么]([?？。]|$)")
var quote = rx("(?s)`[^`]*`|\\x22[^\\x22]*\\x22")

// Classify joins adjacent clauses in one correction but abstains on multiple targets or counterexamples.
func (Local) Classify(prompt string) Intent {
	p := strings.TrimSpace(strings.ToLower(prompt))
	if len(p) > 4096 || p == "" || transient.MatchString(p) || skipInput.MatchString(p) || strings.Contains(p, "```") || explicit.MatchString(p) {
		return Intent{}
	}
	p = quote.ReplaceAllString(p, "")
	if strings.ContainsAny(p, "`\"") || directQuestion.MatchString(p) {
		return Intent{}
	}
	var out Intent
	for _, pat := range patterns {
		if !pat.subject.MatchString(p) {
			continue
		}
		opposite := pat.opposite.MatchString(p)
		if !opposite && (!complaint.MatchString(p) || !pat.objection.MatchString(p)) {
			continue
		}
		if !opposite && !pat.desired.MatchString(p) && !implicitOnly.MatchString(p) {
			continue
		}
		if out.Key != "" {
			return Intent{}
		}
		signal := "omission"
		if opposite {
			signal = "counterexample"
		} else if pat.desired.MatchString(p) {
			signal = "replacement"
		}
		out = Intent{pat.key, signal, opposite}
	}
	return out
}

// ruleInfo renders only maintained engineering vocabulary; non-approved observations are never injected.
func ruleInfo(key string) (string, string) {
	switch key {
	case "generated.edit_source":
		return "生成文件变更但源定义未变", "修改源定义后再生成，合法的纯重新生成除外"
	case "contract.verify_consumers":
		return "契约变更后调用方验证证据不足", "对受影响的消费包执行验证，纯文档变更除外"
	case "go.retest_after_fix":
		return "自动修复后缺少重测记录", "自动修复改动 Go 文件后重新测试相关包"
	case "retry.idempotency":
		return "可重试任务存在重复副作用风险", "检查幂等和重复执行行为，纯只读操作除外"
	}
	return "", ""
}
