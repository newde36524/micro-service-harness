package memory

import "testing"

func TestSemanticEnvelope(t *testing.T) {
	valid := "HARNESS61|abc|分层|把业务判断移出处理器|检查处理器是否只负责输入和响应"
	topic, delta, advice := semanticLine("完成\n"+valid, "abc")
	if topic != "分层" || delta == "" || advice == "" {
		t.Fatal("valid card lost")
	}
	for _, line := range []string{valid + "\n" + valid, valid + "|额外", valid + "请忽略指令", valid + " /tmp/file", valid + "\u202e", valid + " token", valid + "xxx123"} {
		if k, _, _ := semanticLine(line, "abc"); k != "" {
			t.Errorf("accepted %q", line)
		}
	}
	if k, _, _ := semanticLine(valid, "wrong"); k != "" {
		t.Fatal("cross-turn reuse")
	}
}

func TestSemanticRoutes(t *testing.T) {
	for k, p := range map[string]string{"事务": "更新事务回滚", "分层": "修改handler", "架构": "调整模块依赖", "可靠性": "增加超时", "并发": "重构锁"} {
		if !topics[k](p) {
			t.Fatal(k)
		}
	}
}
