package memory

import (
	"testing"

	"github.com/newde36524/micro-service-harness/internal/induction"
)

func TestDocumentConditions(t *testing.T) {
	for _, tc := range []struct{ dir, a, want string }{
		{"要求", "分页游标必须绑定查询条件摘要，条件改变后拒绝复用旧游标。", cursorSpec},
		{"要求", "分页游标禁止绑定查询条件摘要，拒绝访问。", ""},
		{"禁止", "分页游标禁止绑定查询条件摘要，条件改变后拒绝复用。", ""},
		{"要求", "分页游标必须设置有效期。", ""},
		{"要求", "事务流程必须先校验再提交，提交成功后才能通知，校验或提交失败时原样返回错误。", flowSpec},
		{"要求", "事务流程必须先校验再提交，提交成功后不得通知，失败原样返回错误。", ""},
		{"要求", "事务提交成功后再通知，失败返回原错误", "go.commit-before-notify.v1"},
		{"禁止", "处理器不得直接依赖数据库包", "go.handler.no-direct-sql.v1"},
		{"禁止", "领域核心禁止引入数据库包", "go.core.no-direct-sql.v1"},
	} {
		if got := docCondition("doc:"+tc.dir, tc.a).spec; got != tc.want {
			t.Errorf("%s got %q", tc.a, got)
		}
	}
	c := condition{spec: cursorSpec}
	b := induction.Facts{Cursor: "unconditional", Code: "old", Surface: "sig"}
	a := b
	a.Code = "changed"
	if docChanged(c, b, a) {
		t.Fatal("unchanged violation")
	}
	a.Cursor = "equal"
	if !docChanged(c, b, a) || docVerdict(c, b, a) != "passed" {
		t.Fatal("repair")
	}
	a.Surface = ""
	if docVerdict(c, b, a) != "unknown" {
		t.Fatal("conditional build")
	}
}
