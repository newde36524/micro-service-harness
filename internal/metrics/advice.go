package metrics

import (
	"fmt"
	"sort"
)

// Suggest reads one window and returns review notes only. An unprompted check
// is an investigation lead, not a confirmed recall error.
func Suggest(s Summary) []string {
	var keys, notes []string
	for k := range s.Effects {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		a := s.Effects[k]
		add := func(msg string) { notes = append(notes, k+" · "+msg) }
		if a.Unprompted > 0 {
			add(fmt.Sprintf("相关检查未输出提醒 %d/%d，核对拒绝、静音和任务意图，确认漏报后再扩大匹配范围", a.Unprompted, a.WithCheck+a.Unprompted))
		}
		f := a.FalsePositive
		switch {
		case f.Total >= 10 && f.Count*2 >= f.Total:
			add("已评误报 " + f.String() + "，人工复核是否停用")
		case f.Total >= 5 && f.Count*5 >= f.Total:
			add("已评误报 " + f.String() + "，复核误触发词并缩小范围")
		case f.Total < 5:
			add(fmt.Sprintf("仅有 %d 条评价，补充人工标注，暂不调整启用状态", f.Total))
		}
		if a.ShownIssues >= 2 {
			add(fmt.Sprintf("提醒后仍失败或被纠正 %d/%d 次，复核内容并补充可执行检查步骤", a.ShownIssues, a.Shown))
		}
	}
	if len(notes) == 0 {
		notes = append(notes, "暂无足够证据支持规则变更")
	}
	return notes
}
