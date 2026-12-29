# micro-service-harness

[Apache-2.0](LICENSE) · Go · SQLite · Codex Hooks

**让 Codex 在下一次开发时记得上一次纠正，并用测试检查它是否真的做到了。**

micro-service-harness 是面向多种工程的本地 Codex 扩展，提供跨会话工程记忆，并为 Go 和 [micro-service-template](https://github.com/newde36524/micro-service-template) 提供更深入的检查。它通过 Codex Hooks 接收开发事件，用 SQLite 保存工程经验和验证记录，在相关任务中提醒 Codex，并在交付前检查是否遗漏了必要的测试。

它是一个按事件运行的 Go 命令行程序。安装在开发者的电脑上即可，模板和业务服务无需引入依赖。停用或卸载 Harness 后，项目仍可独立构建、运行和派生。日常使用不需要常驻服务、Docker 或额外的模型 API Key。

[快速安装](#首次安装与部署) · [日常使用](#日常使用) · [自检与补验](#自检与补验) · [数据与权限](#数据与权限) · [技术文档](#技术文档)

## 一个例子：事务提交后再通知

假设 Codex 在订单事务提交前就发送了通知。你在同一会话里指出问题。

> 你把通知发早了。事务提交失败时，外部已经收到了成功消息。应该等提交成功再通知，失败时原样返回错误。

1. **从纠正中学习。** Harness 关联上一轮操作和本轮代码变化。证据充分时，可借助当前 Codex 会话把这次纠正提炼成一条可复用的工程经验。
2. **跨会话提醒。** 经验启用后，下次开发另一个涉及事务和通知的功能时，Harness 可以在任务开始时提醒 Codex。初始描述过于简单时，还能根据实际 Go 代码变化再次匹配。
3. **检查实际代码。** 如果项目已启用相应检查，Harness 会检查支持的调用路径。发现先通知再提交的实现时，可按授权要求 Codex 修正并复检。
4. **核对结果。** 关联的业务测试可以分别验证提交成功和失败两个分支。报告区分经验已召回、代码符合检查条件和测试实际通过。缺少证据时保留未知状态。

这条经验可以用于订单、结算等不同业务。它只能约束已识别的执行路径，无法单独保证消息可靠投递。提交成功后投递失败的场景还需要[一致性与补偿测试](docs/m92.md)。

## 为什么叫 Harness

这里的 Harness 指围绕编码智能体建立的工程约束和反馈机制。Codex 负责理解任务、选择工具和执行修改。Hook 是双方交换信息的接口。micro-service-harness 负责选择相关经验、记录变更证据、检查测试结果，并在满足条件时请求 Codex 继续处理。

更准确地说，这是一个 **Codex 的工程记忆与验证扩展**。它依赖 Codex 提供的事件和执行权限，不接管模型调用、工具调度或沙箱。没有收到完整事件时，它只能对可观察到的部分作出判断。

设计背景可参考 OpenAI 的 [Harness engineering](https://openai.com/index/harness-engineering/)。

## 工作原理

```text
Codex 桌面端或 CLI
  ├─ SessionStart / UserPromptSubmit    识别项目、读取规范、召回经验
  ├─ PreToolUse / PostToolUse           跟踪文件变更、补充提醒
  ├─ PostModelRequest                   记录模型请求事件
  └─ Stop                               核对验证证据，必要时请求续跑
                    │
              本地 Go 程序
                    │
                 SQLite                 项目身份、经验、执行证据、周报
```

- **项目注册**只按本机登记的真实路径匹配。无需 Git 历史、仓库地址、入口指纹或项目标记文件。未注册的模板和副本也会被忽略。
- **经验作用域**默认限于项目。主动共享后按模板、框架、语言和全局匹配。注册本身不会授予模板身份。[查看匹配依据与示例](docs/m13.md)。
- **工程规范**来自根目录 `AGENTS.md` 和受支持的开发文档。Harness 跟踪来源变化。需要提炼预置规则之外的规范时，可在新会话中说“请提炼项目工程规范”。
- **并发与中断**按会话、轮次和工具调用编号追踪。两个会话同时修改同一映射文件时，归属不明的变化会标记为未知，其他可确认的文件仍可检查。Harness 不会锁住编辑器或阻止文件写入。

## 首次安装与部署

**扩展只安装一次，每个工程注册一次。** 直接复制代码、解压 ZIP、改名或重新初始化 Git 都可以使用。安装与注册不会向目标工程写入配置、标记或数据库。业务开发和测试仍可能按你的授权修改文件。

> 从 v1.2.0 起，Harness 会按技术栈隔离经验。已有用户请更新原 Hook 路径的程序、个人 Skill 及独立后台副本。M12 已注册项目在下次访问时自动重新识别，旧版本未注册的项目需要执行一次注册。

准备与 [go.mod](go.mod) 匹配的 Go 工具链和支持 Hooks 的 Codex CLI。即使日常使用桌面端，首次安装时也需要在 CLI 中确认信任。

### 可选：让 Codex 安装

macOS 和 Linux 用户需先安装 Python 3、Go 和 Codex CLI。

推荐使用 [main 分支 Skill 源码包](https://raw.githubusercontent.com/newde36524/micro-service-harness/main/dist/install-micro-service-harness.zip)，首次安装编译随附源码。新版轻量脚本（不含 assets/source）从 GitHub 正式发布页解析最新版本，指定该版本安装并核对产物。无法确定版本、代理缺少指定版本或校验失败时停止，不降级。

新版源码包在打包时将构建输入与本地可见的正式标签逐一比对。匹配时，首次安装和重复执行都会显示版本、构建来源、标签提交和源码指纹，例如 `v1.3.0（Skill 随附源码本地编译，标签提交 d17522cd259b，源码指纹 7be2bd2e6e29）`。未匹配时显示“未标注版本”。安装时校验包内清单与源码，校验失败则停止。Go 的 `go version -m` 在主模块行显示版本，下面的 `=> ./source (devel)` 表示编译使用了本地源码。

以下是已发布的 v1.3.0 附件，保留发布时的安装逻辑。

- [v1.3.0 轻量安装包](https://github.com/newde36524/micro-service-harness/releases/download/v1.3.0/install-micro-service-harness.zip) 首次安装通过 `go install` 获取 `@latest`，会跟随最新发布版。若代理仍返回 v1.0.x 或 v1.1.x，脚本会回退到 v1.2.0。
- [v1.3.0 随附源码包](https://github.com/newde36524/micro-service-harness/releases/download/v1.3.0/install-micro-service-harness-source-v1.3.0.zip) 首次安装固定编译 v1.3.0，仍需下载或缓存 Go 依赖。需要指定版本时请选择此包。

解压到 `${CODEX_HOME:-$HOME/.codex}/skills/`，保留 `install-micro-service-harness` 目录。更新 Skill 时请整体替换该目录，避免残留旧源码。

重新打开 Codex，在目标项目或其子目录输入：

```text
$install-micro-service-harness
```

Skill 从会话的实际工作目录向上查找最近的工程清单，例如 `go.mod`、`package.json` 或 `pyproject.toml`，安装或复用扩展，自动注册该工程并回读结果。

两种安装包都会在检测到已有安装时通过 Git 查询 GitHub main 分支。该分支可能领先正式版。新版脚本在提交不同时比较 go.mod、go.sum 和 cmd、internal 下的非测试 Go 源码及 .gotmpl 模板。仅文档、测试或 Skill 变化不会提示升级。构建输入不同或本机缺少可比对的版本信息时，Codex 会询问是否升级。旧版 v1.3.0 附件仅比较提交号。选择保留仍会继续注册。离线或缺少 Git 时跳过检查。升级会核对已确认的提交，编译验证后原路径替换 Harness，保留 Hook 配置。独立定时任务副本及 Skill 自身不随之更新。没有工程标记时只安装扩展，不猜测当前目录。不会自行升级、恢复已暂停的项目或代替用户信任 Hooks。

首次安装后执行第 2 步。看到 `registered=project:…` 后无需重复执行第 3 步。使用命令行安装则从第 1 步开始。

### 1. 用 Go 安装

在任意目录安装。Go 会将可执行文件放入 `GOBIN`，未设置时通常使用 `$(go env GOPATH)/bin`。请确保该目录在 `PATH` 中。

```sh
go install github.com/newde36524/micro-service-harness/cmd/harness@v1.3.0
harness extension install
harness extension status
```

注册后用 `harness stack` 检查识别结果。若提示未知命令，请按本节开头的升级说明处理。

看到 `user_hooks=6/6 paused=false` 表示六个 Hook 已配置且扩展未暂停。安装会更新 `$CODEX_HOME/hooks.json`，默认路径为 `~/.codex/hooks.json`。配置引用二进制文件的绝对路径。若曾从源码目录安装，请先用旧路径运行 `extension uninstall`，再从新路径安装并核对信任。

### 2. 在 Codex 中确认信任

在当前终端运行 `codex`，进入 CLI 后输入 `/hooks`。逐项核对六条指向 `command -v harness` 所显示路径的 `hook --family` 命令，确认可信后启用。退出 CLI，之后在目标项目中开启新会话即可。无需为每个派生项目重复安装。

### 3. 注册目标项目

在目标项目根目录或其子目录运行：

```sh
harness register
harness extension detect
harness projects
harness stack
```

也可从任意位置执行 `harness register /path/to/order-service`。显式路径就是注册边界。使用绝对路径或相对路径均可，符号链接会解析成实际目录。不要注册包含多个无关项目的上级目录。

| 场景 | 命令 |
| --- | --- |
| 查看已注册项目和启用状态 | `harness projects` |
| 暂停单个项目 | `harness projects disable PATH` |
| 恢复单个项目 | `harness projects enable PATH` |
| 已在文件系统改名或移动，迁移原身份 | `harness projects move OLD NEW` |
| 取消注册，保留历史 | `harness unregister PATH` |
| 取消当前项目注册 | `harness unregister` |

将 `PATH`、`OLD`、`NEW` 替换为实际根目录。先移动目录，再更新绑定，避免先在新路径注册。复制成新项目时使用 `register`。原路径被其他项目复用前请先注销。已注销的同一路径重新注册时会恢复旧身份。

### 可选：验证会话采集

`harness extension detect` 应显示项目编号和实际根目录。`unregistered` 表示当前目录未生效，请检查注册路径和启用状态。嵌套的独立工程需单独注册。单纯新增或删除 Git 记录不会改变身份。

在目标工程的 Codex 新会话里通过输入框发送“请输出当前工作目录，不修改文件”。完成后运行 `harness doctor` 和 `harness check`，核对 `user_trust=6/6`、项目编号以及事件增量。详见[注册与迁移](docs/m12.md)和[故障排查](docs/m105.md)。

## 项目识别和经验共享

在已注册项目运行 `harness stack` 查看语言、框架、模板与判断依据，运行 `harness guidance` 查看从 AGENTS.md、CONTRIBUTING.md 和开发文档识别到的工程规范。普通 Go 服务无需继承模板经验，Express 项目也可以独立学习和召回纠正。缺少可靠技术栈信息时只使用项目经验和主动共享的全局经验。

| 作用域（同一规则键按从上往下的优先级匹配） | 在经验来源项目执行 | 可见范围 |
| --- | --- | --- |
| 项目 | `harness memory scope project ID` | 默认，仅本项目，也用于撤回共享 |
| 模板 | `harness memory scope template ID` | 同一模板版本的工程 |
| 框架 | `harness memory scope framework ID` | 同框架，例如 Express |
| 语言 | `harness memory scope language ID` | 同语言，例如 Go |
| 全局 | `harness memory scope global ID` | 本机所有已注册工程 |

用 `harness memory list` 获取 ID。共享只移动一条已启用经验的适用范围，不会复制项目历史、测试授权或策略。接收项目可执行 `harness memory mute ID` 屏蔽共享提醒。来自项目文档的语义经验绑定原文，不支持直接共享。

**能力边界**　非 Go 工程支持项目注册、规范识别、纠正学习、经验召回与统计。Go 契约扫描、Go 测试发现、修复和复检需要 Go 模块。识别出框架不会授权执行仓库脚本。

## 日常使用

正常向 Codex 描述需求即可。发现错误时，尽量在同一会话的下一轮说明哪里错了、为什么以及期望行为。下列命令均在目标仓库执行。

| 想了解什么 | 命令 |
| --- | --- |
| 最近的自检和中断记录 | `harness check` |
| 项目规范及来源 | `harness guidance` |
| 现有经验和候选 | `harness memory list` |
| 某条经验的证据与作用域 | `harness memory explain ID` |
| 已有业务测试与经验的关联 | `harness runtime discover` |
| 最近七天的建议 | `harness stats --days 7 --advice` |
| 本周进展与上周同期 | `harness weekly --current` |
| 最近一个完整自然周 | `harness weekly` |

**经验审核。** 将 `ID` 换成实际编号。对待审候选，用 `harness memory approve ID` 接受或用 `harness memory reject ID` 拒绝。部分明确偏好可直接启用。启用提醒、允许自动修复和运行项目测试是不同的权限。详见[规范提炼](docs/m81.md)和[自动测试模式](docs/m87.md)。

**评估效果。** 重点观察首次遵循率、自动修复成功率和重复违规率，同时看样本数与事件完整性。`0/0` 表示缺少可评价样本。实验数据与日常任务分开统计。macOS 用户可选装[定时周报](docs/m52.md#周报与定时任务)。

## 自检与补验

### 默认自动发现

无需准备 JSON 文件。注册 Go 模块后，Harness 会在会话启动和新任务开始时扫描当前 Go 模块，根据生成文件头、goctl 目录结构、Proto 导入和 Go 包反向依赖识别受影响的包。扫描在本地完成，不调用模型、运行生成器或自动执行项目测试。

```sh
harness policy discover   # 只读预览推断结果，可在首次会话前使用
harness policy status     # 查看当前生效的策略和严格模式状态
```

默认仅报告。修改已识别的契约后，Codex 可按提示在授权范围内执行 `harness verify 轮次编号`。只通过编译的包会单独统计，所有包都没有实际通过的测试时不会判为通过。任务中依赖映射发生变化时，请开启下一轮刷新。

`contracts` 列出契约及关联包，`generated` 指向源定义。多个 API 共用生成物时以 `sources` 中的完整列表为准。`unresolved` 表示无法可靠关联的文件。静态扫描可能多选同一服务下的 API，无法保证覆盖跨仓库、动态调用和嵌套模块。详见 [M11 发现规则与验收](docs/m11.md)。

### 高级选项：手动配置

已有手动策略优先，升级后保留原设置。仅在需要明确限定调用方、处理特殊目录或强制补验时配置。假设修改 `api/order.proto` 时必须验证两个 Go 包，可以在仓库外准备如下 JSON 文件。请先替换为实际存在的文件和包路径。

```json
{
  "contracts": {
    "api/order.proto": ["./apps/client", "./apps/admin"]
  },
  "requireReceipt": true,
  "allowCompileOnly": false
}
```

假设文件保存为 `$HOME/order-policy.json`，按需选择一种模式。

| 模式 | 命令 |
| --- | --- |
| 仅报告，适合首次试用 | `harness policy "$HOME/order-policy.json"` |
| 严格模式，缺少必要回执时请求 Codex 补验 | `harness policy "$HOME/order-policy.json" --strict` |
| 停用映射并保持关闭 | `harness policy off` |
| 替换手动配置，恢复自动发现 | `harness policy auto` |

策略载入本机 SQLite，更新文件后需重新加载。严格模式下，Codex 按 Hook 提示执行 `harness verify`，在现有权限内运行映射的 Go 测试。补验失败或证据不完整时，请查看报告中的未验证项。自检只覆盖已映射或已适配的场景，仍需保留项目自身的 CI 和代码评审。

## 数据与权限

- 本地数据库位于 `~/.micro-service-harness/state.db`。执行证据、纠正摘要和项目路径可能包含私有信息。公开问题报告前请脱敏，不要上传本机数据库、原始会话或凭据。
- 语义提炼和自动修复可使用当前 Codex 会话，会消耗 Codex 额度。运行测试会执行仓库代码。技术栈匹配仅表示结构兼容，无法证明派生来源。请仅对可信项目启用自动执行。
- `harness extension off` 暂停本机接入，`harness extension on` 恢复。迁移二进制前先执行 `harness extension uninstall` 移除用户级命令。卸载保留数据库和旧版项目级配置，完成后重开会话。

## 技术文档

| 主题 | 阅读入口 |
| --- | --- |
| 安装、身份与继承 | [路径注册与模板继承](docs/m12.md) · [用户级扩展](docs/m8.md) · [自检策略](docs/m52.md#自检与补验) |
| 学习与召回 | [语义提炼](docs/m61.md) · [动态召回](docs/m7.md) · [同义表达与冲突](docs/m82.md) |
| 评估与维护 | [指标口径](docs/m5.md) · [采集可信度](docs/m66.md) · [经验生命周期](docs/m67.md) |
| Go 代码与业务测试 | [遵循度检查](docs/m83.md) · [自动补测](docs/m88.md) · [go-zero、gRPC 和 Asynq](docs/m9.md) |
| 并发与恢复 | [并行工具追踪](docs/m104.md) · [多会话与异常中断](docs/m105.md) |

<details>
<summary>按版本查阅全部专题文档</summary>

- [M14 日常开发有效性与经验治理](docs/m14.md)
- [M13 技术栈识别与经验隔离](docs/m13.md)
- [M12 路径注册和无 Git 项目](docs/m12.md)
- [M11 安装和自动发现](docs/m11.md)
- [M3 桌面验收记录](docs/m3-acceptance.md)
- [M4 · 从纠正到项目经验](docs/m4.md)
- [M5 持续评估](docs/m5.md)
- [M6 从纠正中学习工程经验](docs/m6.md)
- [M7 开发中二次召回和复检](docs/m7.md)
- [M8 可选的本机扩展](docs/m8.md)
- [M9 模板业务检查与复检](docs/m9.md)
- [M10 多实例竞争恢复与并发核账](docs/m10.md)
- [M4.1 项目身份和经验作用域](docs/m41.md)
- [M5.1 回归与人工复核](docs/m51.md)
- [M5.2 使用手册](docs/m52.md)
- [M5.3 健康监控与经验执行证据](docs/m53.md)
- [M6.1 用当前 Codex 会话提炼语义经验](docs/m61.md)
- [M6.2 召回、人工合并与遵循评估](docs/m62.md)
- [M6.3 从经验生成检查，修复后复检](docs/m63.md)
- [M6.4 自评编号和多次 Stop 审计](docs/m64.md)
- [M6.5 经验遵循和自动修复统计](docs/m65.md)
- [M6.6 采集完整性与评估可信度](docs/m66.md)
- [M6.7 经验生命周期](docs/m67.md)
- [M6.8 适用机会和自动验收](docs/m68.md)
- [M6.9 语义经验适用机会](docs/m69.md)
- [M7.2 跨函数与跨包二次召回](docs/m72.md)
- [M7.3 下游变更的反向影响分析](docs/m73.md)
- [M8.1 工程规范持续学习](docs/m81.md)
- [M8.2 同义召回与低干扰提炼](docs/m82.md)
- [M8.3 用实际 Go 变更核对文档经验](docs/m83.md)
- [M8.4 跨模块事务流程检查](docs/m84.md)
- [M8.5 运行时业务验证](docs/m85.md)
- [M8.6 业务测试发现与自动启用](docs/m86.md)
- [M8.7 测试能否发现工程缺陷](docs/m87.md)
- [M8.8 自动补充分支测试](docs/m88.md)
- [M8.9 多文件、复合条件与跨服务路径补测](docs/m89.md)
- [M9.1 真实事务与队列复检](docs/m91.md)
- [M9.2 自动发现依赖与投递补偿验证](docs/m92.md)
- [M9.3 多字段模型、定时补偿与消费幂等](docs/m93.md)
- [M9.4 真实调度、双进程竞争与故障接管](docs/m94.md)
- [M9.5 长任务回归检查清单](docs/m95.md)
- [M9.6 复制分区与双主节点故障演练](docs/m96.md)
- [M9.7 自动选主、分区隔离与数据恢复](docs/m97.md)
- [M9.8 客户端连续性与不确定提交](docs/m98.md)
- [M9.9 进程崩溃、双 Router 与并发重放](docs/m99.md)
- [M10.1 批量恢复与并发控制](docs/m101.md)
- [M10.2 进程退出后的租约回收、锁冲突与持续负载](docs/m102.md)
- [M10.3 跨系统租约接管与两小时资源观察](docs/m103.md)
- [M10.4 并行工具与自检恢复](docs/m104.md)
- [M10.5 多会话与中断恢复](docs/m105.md)
- [micro-service-harness · MVP 设计](docs/mvp.md)

</details>

## 参与贡献

欢迎提交可复现的问题、误报或漏报案例。请附上操作系统、Go 与 Codex 版本、最小复现步骤、期望结果和脱敏后的实际输出。涉及 Hook 的改动，建议同时覆盖正常、事件缺失和重复触发三种情况。

在 Harness 仓库运行基础检查。

```sh
go mod verify
go test ./...
go vet ./...
go test -race ./internal/check
```

部分回归脚本需要 Python 3 和相邻的模板仓库。数据库故障演练与压力测试需单独准备隔离环境，日常安装无需运行这些实验。

## 许可证

本项目采用 [Apache License 2.0](LICENSE)（`SPDX-License-Identifier: Apache-2.0`）。在遵守协议条款的前提下，可以使用、修改和分发本项目，包括商业用途。

第三方依赖适用各自的许可证。分发编译后的二进制文件时，请一并核对所含依赖的许可证和声明文件。
