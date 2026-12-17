# core-protocol-and-edge-skeleton 规格审查证据

- 审查时间：2026-12-17T05:47:16Z
- Change：`core-protocol-and-edge-skeleton`
- 规划状态：`spec_review`，未获人工批准，不进入实现
- 契约哈希算法：change 目录内文件按相对路径排序，排除 `tasks.md` 与 `.openspec.yaml`，逐文件拼接 `relative_path + NUL + bytes` 后取 SHA-256
- 契约哈希：`a6f7a7a953381ef7eff4407ab090fc2e7ef2ba121684df7555e2ac34acddbb2c`
- 被哈希文件：`README.md`、`design.md`、`proposal.md`、`specs/local-space-identity/spec.md`、`specs/node-runtime/spec.md`

## 严格校验

命令：

```text
openspec validate core-protocol-and-edge-skeleton --strict
```

实际输出：

```text
Change 'core-protocol-and-edge-skeleton' is valid
```

退出码：`0`

`openspec status --change core-protocol-and-edge-skeleton --json` 显示 `isPlanningComplete=true`、`isComplete=true`，四个产物 `proposal`、`specs`、`design`、`tasks` 均为 `done`。这仅证明结构完整，不替代人工批准。

路线门禁：

```text
python3 /Users/hainagou-laikunqi/Developer/personal/justin-mc-lai-skills/scripts/openspec_loop_check.py --repo .
loop check passed
```

退出码：`0`。为让门禁正确解析，路线表 `change` 列改用纯名称，`depends_on` 列用实际 change 名称与 `-`，不改变依赖语义。

## 独立审查

独立审查者未写入任何产物。首轮结论 `ISSUES`，指出 10 项问题：命令幂等重试次序、无授权变化时快照无法续签、节点读取/订阅缺少签名授权契约、审批动作摘要未落模型、owner 修改角色/节点范围缺少服务与任务、暂停恢复 epoch 与运行实例规则不一致、最后 owner 保护、`pruned_through_seq` 未持久化、规范编码文法不完整、包路径不一致。

写入者已逐项修订，并重新通过 `openspec validate ... --strict`。独立复核结论为：

```text
PASS

10 项问题均已实质修复，且未发现阻断性矛盾。
```

复核覆盖命令验签后先查收件箱、`directory_seq` 续签、签名读取授权、审批动作绑定、最后 owner 保护、暂停/恢复 epoch、`pruned_through_seq` 跨重启、完整编码文法与独立黄金向量、包路径一致性，并确认范围未提前包含 UI、网络、中继、真实 Agent、Provider、SSH 或 worktree。

非阻断残余风险（实现时注意，不改变当前规格）：

- 实现验证中应对认领确认与设备撤销补齐 20 并发管理幂等矩阵，并在任务 2.6 的成功/失败审计覆盖快照续签。
- 收到更高目录版本通知但拉取失败时，节点可在当前 `valid_until` 内继续使用旧快照，延迟受离线授权宽限期约束。
- 假适配器只证明运行时编排与本地事务效果；真实 Agent 的外部副作用幂等由 change 3 单独设计。

## 范围与状态

- 本 change 仅覆盖 C1 节点运行时与 C4 本地 Space 身份授权，不含后续 change。
- 无用户界面；UX 验收显式为 0 用户步骤、0 个新概念、主流程步骤 N/A。
- 未写业务代码、未执行 apply、未提交 Git、未合并主分支、未归档、未发布。
- 仍需负责人真实执行 `human_approve`；在人工批准记录与当前哈希一致前，不得进入实现。
