package memory

import "testing"

func TestConditionCompiler(t *testing.T) {
	for _, tc := range []struct{ topic, advice, want string }{
		{"事务", "事务提交成功后再通知，失败返回原错误", "go.commit-before-notify.v1"},
		{"事务", "提交前先通知，提交成功后再次通知", ""},
		{"事务", "事务提交成功后写日志", ""},
		{"分层", "处理器不得直接依赖数据库包", "go.handler.no-direct-sql.v1"},
		{"架构", "领域核心禁止引入数据库包", "go.core.no-direct-sql.v1"},
		{"架构", "适配器禁止引入数据库包", ""},
		{"可靠性", "增加幂等处理", ""},
	} {
		c := compileCondition(tc.topic, tc.advice)
		if c.spec != tc.want {
			t.Errorf("%s generated %q", tc.advice, c.spec)
		}
	}
}
