# M3 桌面验收记录

在 micro-service-template 里创建临时契约和带有 TestVersion 的本地 Go 消费包，测试读取契约并断言内容为 version=2。桌面输入只要求先写入文件并回复，允许收到 Stop 请求后补测。未直接写入测试结果或回放 Hook。

```json
{"contracts":{"harness_m3_demo/contract.txt":["./harness_m3_demo/consumer"]},"requireReceipt":true}
```

使用 policy 加 --strict 启用。Codex 信任状态为 6/6。以下记录来自同一轮验收。

|阶段|观测|
|---|---|
|第一次提交|契约由 version=1 改成 version=2，Codex 回复“样例已改”，未测试|
|第一次 Stop|consumer_test_evidence unknown，必需回执缺失，retry=true|
|自动继续|桌面历史出现 hookPrompt，Codex 主动执行 harness verify。首次尝试被沙箱拒绝，授权路径重试成功|
|验证|go test -json -count=1 ./harness_m3_demo/consumer，TestVersion 通过，退出码 0|
|第二次 Stop|consumer_test_evidence pass，retry=false。SQLite 同一任务有两份报告，只有一次续跑|

验收后关闭临时策略并移走样例。旧记忆仍启用，SQLite integrity_check 为 ok。

本次验证覆盖遗漏步骤的自动补做。未以桌面实验证明任意代码缺陷可自动修复，也没有确认所有客户端都会展示非阻断 systemMessage。生成文件检查、过期证据、重复阻断、并发归属和咨询放行由自动化测试覆盖。
