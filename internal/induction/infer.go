package induction

import (
	"fmt"
	"regexp"
	"strings"
)

var edit = regexp.MustCompile("改|更新|写入|编写|新建|创建|添加|调整|新增|导出|整理|输出|生成|保存|修复|格式化|write|create|edit|update")
var objection = regexp.MustCompile("又|漏|忘|应该|应当|不对|不该|不能|错了|不规范|说过|记住|少了|纠正|改成|改为|需要|统一|希望|得先")
var excluded = regexp.MustCompile("示例|假设|测试提示|引用|解释|举例|翻译|只读|只讨论|无需|不用|不要提醒|忽略|取消|禁用|不要修改|不修改|别改|仅查看|[<>‘’“”‘「」]|(?m)^\\s*>|提示词|跨项目|全局|所有项目|\\x60\\x60\\x60")
var oneOff = regexp.MustCompile("临时|本次|这次|暂时|这回")
var generalFormat = regexp.MustCompile("格式|排版|样式|风格|写法")
var dimensions = map[string]*regexp.Regexp{
	"indent":   regexp.MustCompile("缩进|indent|制表符"),
	"eof":      regexp.MustCompile("末尾|文件尾|结尾|末行|最后一行|eof"),
	"eol":      regexp.MustCompile("换行符|行尾格式|crlf|\\blf\\b"),
	"trailing": regexp.MustCompile("行尾空格|尾随空格|尾部空格|行末空格|行尾空白|尾随空白"),
	"order":    regexp.MustCompile("排序|升序|降序|顺序|字典序"),
	"distinct": regexp.MustCompile("去重|重复行|重复项"),
}
var values = map[string]map[string]string{
	"indent":   {"1": "1 个空格", "2": "2 个空格", "3": "3 个空格", "4": "4 个空格", "5": "5 个空格", "6": "6 个空格", "7": "7 个空格", "8": "8 个空格", "tab": "制表符"},
	"eof":      {"one": "保留一个换行符", "none": "不加换行符"},
	"eol":      {"lf": "LF", "crlf": "CRLF"},
	"trailing": {"clean": "清除行尾空白"},
	"order":    {"asc": "按行字典序升序排列", "desc": "按行字典序降序排列"},
	"distinct": {"unique": "去除重复行"},
}
var labels = map[string]string{"indent": "缩进", "eof": "文件末尾", "eol": "换行符", "trailing": "空白处理", "order": "行顺序", "distinct": "行去重"}

var widthRE = regexp.MustCompile(`([0-9]+|[一二三四五六七八九两]) *(?:个)? *空格`)

// Focus keeps only a correction axis. With no named axis, accept a
// formatting complaint only when the repair later isolates a single change.
func Focus(prompt string) string {
	p := strings.ToLower(strings.TrimSpace(prompt))
	if len(p) > 2048 || oneOff.MatchString(p) || excluded.MatchString(p) || strings.ContainsAny(p, "?？\n") {
		return ""
	}
	if f := checkFocus(p); f != "" {
		return f
	}
	if !objection.MatchString(p) || strings.Contains(p, "`") {
		return ""
	}
	key := ""
	for k, re := range dimensions {
		if re.MatchString(p) {
			if key != "" {
				return ""
			}
			key = k
		}
	}
	if key == "" && generalFormat.MatchString(p) {
		return "infer-format"
	}
	if key == "order" {
		if strings.Contains(p, "降序") && !strings.Contains(p, "升序") {
			return "order=desc"
		}
		if strings.Contains(p, "升序") && !strings.Contains(p, "降序") {
			return "order=asc"
		}
	}
	if key == "indent" {
		if ms := widthRE.FindAllStringSubmatch(p, -1); len(ms) > 0 {
			width := ms[len(ms)-1][1]
			if width == "两" {
				width = "2"
			}
			if i := strings.Index("一二三四五六七八九", width); i >= 0 {
				width = fmt.Sprint(i/3 + 1)
			}
			return key + "=" + width
		}
	}
	return key
}

// Proposal has no free-form instructions or command arguments.
type Proposal struct{ Kind, Field, Value string }

func (p Proposal) Key() string { return "learned." + p.Kind + "." + p.Field + "." + p.Value }
func (p Proposal) Advice() string {
	if kindRE.MatchString(p.Kind) && p.Field == "check" && checks[p.Value] != "" {
		return fmt.Sprintf("修改 .%s 文件后，交付前核对 %s 检查是否适用并验证结果。沿用项目的授权和检查范围。", p.Kind, checks[p.Value])
	}
	if !kindRE.MatchString(p.Kind) || values[p.Field][p.Value] == "" {
		return ""
	}
	return fmt.Sprintf("写入 .%s 文件时，核对%s。建议采用%s。", p.Kind, labels[p.Field], values[p.Field][p.Value])
}

// Infer requires continuity between the actual prior artifact and its repair.
func Infer(before, after Facts, field string) (Proposal, bool) {
	if field == "infer-format" {
		field = ""
		for axis, value := range after.Fields {
			if axis == "order" || axis == "distinct" || before.Fields[axis] == "" || before.Fields[axis] == value {
				continue
			}
			if field != "" {
				return Proposal{}, false
			}
			field = axis
		}
	}
	field, want, _ := strings.Cut(field, "=")
	p := Proposal{after.Kind, field, after.Fields[field]}
	if want != "" && want != p.Value {
		return p, false
	}
	return p, before.Kind == after.Kind && before.PathID != "" && before.PathID == after.PathID && before.Digest != after.Digest && before.Fields[field] != "" && before.Fields[field] != p.Value && p.Advice() != ""
}

// JSON responses, tool schemas and examples are not project file edits.
var jsonFile = regexp.MustCompile(`(?:[a-z0-9_./-]+[.]json(?:$|[^a-z0-9_])|json[ ]*(?:文件|配置|清单|文档|file|config)|(?:文件|配置)[ ]*(?:为|成)?[ ]*json)`)
var responseOnly = regexp.MustCompile(`(?:仅|只)(?:需)?(?:输出|返回|回复)|json only|response_format|output schema|response schema`)

// Matches requires an editing request in the same format. A task-specific
// property instruction wins over a recommendation.
func (p Proposal) Matches(prompt string) bool {
	s := strings.ToLower(prompt)
	if p.Kind == "json" && (!jsonFile.MatchString(s) || responseOnly.MatchString(s)) {
		return false
	}
	if p.Field == "indent" && (strings.Contains(s, "单行") || strings.Contains(s, "压缩") || widthRE.MatchString(s)) {
		return false
	}
	if p.Advice() == "" || len(s) > 4096 || !edit.MatchString(s) || excluded.MatchString(s) || strings.ContainsAny(s, "?？") || strings.Contains(s, "不要") || strings.Contains(s, "禁止") || (p.Field != "check" && dimensions[p.Field].MatchString(s)) || (p.Field == "check" && checkIn(s) != "") {
		return false
	}
	return regexp.MustCompile("(^|[^a-z0-9_])" + p.Kind + "([^a-z0-9_]|$)").MatchString(s)
}
