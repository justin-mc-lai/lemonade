# relay-and-path-fallback 规格独立评审记录

- 时间：2026-12-17T10:08:34Z
- Change：`relay-and-path-fallback`
- 评审模式：独立 verifier 子代理自动评审（`mode=automated`，`human_approved=false`）
- 评审者：`verifier:aee5032509f5c9ff7`（全新独立子代理，只读评审，未修改任何产物）
- 完整规格集合摘要（`change_sha256`，算法见 `scripts/openspec_gate.py`）：`cfaf0b6c0a9ec13a6ce1833830621680990f6db889221ce9ac4c304971faff6f`
- 严格校验：`openspec validate relay-and-path-fallback --strict` 输出 `Change 'relay-and-path-fallback' is valid`，退出码 0（INFO：目标主 spec `local-space-identity` 尚不存在，归档顺序留待 change 1 归档之后）
- Gate：`python3 scripts/openspec_gate.py --repo .` 输出 `lemonade openspec gate passed`，退出码 0
- 结论：`PASS`
- 范围冻结：仅评审 blocker 与 major 是否阻断；minor 记录不阻断，不触发新一轮送审

## 评审范围

完整读取 change 2 的 `proposal.md`、`design.md`、`tasks.md`、三份 spec（`encrypted-transport`、`lan-discovery`、`local-space-identity`）、`docs/app/verification/relay-and-path-fallback/prd-traceability.md`，并对照 `lemonade.md` v1.5 §6.6/§6.10、`docs/app/architecture.md` §7.1–7.2、`docs/app/decisions.tsv` D-006/D-007/D-019/D-023/D-024/D-025、`docs/app/tech-stack.md`、`docs/app/roadmap.md` 与 change 1 现有代码契约。

## 评审结论

- Blocker：无
- Major：无
- 结论：`PASS`。规格契约、PRD 对齐矩阵与真源一致，可进入实现阶段；实现阶段测试或 E2E 失败先在代码和测试中修复，只有真实 PRD 或契约冲突才重开规格。

## Minor（仅记录，不阻断，不触发新一轮送审）

1. `tasks.md:20` 任务 4.1 写“超限/篡改/非零 nonce 关闭”，与 `specs/encrypted-transport/spec.md:11,19` 和 `design.md:50` 的“nonce 异常/回绕/复用关闭”不一致；验证清单未显式列出“重放旧握手”。实现按 spec/design 执行并补重放旧握手测试。
2. `specs/encrypted-transport/spec.md:159` 同句既要求二维码/邀请候选标明 `Kind`，又规定未标明时按 `lan`+`qr` 注入。实现按“调用方未提供 `Kind` 时默认 `lan`+`qr`”处理。
3. `specs/encrypted-transport/spec.md:179` 单候选超时写死 `min(400ms, 剩余直连预算)`，而 `design.md:79` 与 `tasks.md:26` 暴露 `PathBudget.CandidateTimeout`（零值 400ms）。实现统一为 `min(配置值默认 400ms, 剩余直连预算)`。
4. `specs/encrypted-transport/spec.md:123,227` “中继 MUST 不保存任何业务载荷或密文正文”与 `design.md:69-70` 的有界内存队列/临时路由存在字面张力；`architecture.md:313` 写中继维护“租约”，而 `design.md:118` 将租约授权/续期留给 change 6。实现与验证按“不持久化、仅瞬时内存队列与路由状态；本 change 不含控制面租约”界定明文/存储边界。
5. `specs/encrypted-transport/spec.md:63` 节点验证项含“撤销版本”，`TransportAuth` tags 1..11 无该字段；实际通过最新已签目录快照的设备 active/角色/范围校验，实现按 `design.md:59-62` 执行。
6. `prd-traceability.md:19-25` 追溯矩阵可补注：PRD §6.6.3 字面顺序与统一后的 `Tailscale → 局域网（mDNS、二维码/邀请、目录、缓存）→ 中继` 的取舍（D-023/architecture/roadmap/tech-stack 已同步）；PRD §6.6.2“每节点独立、创建者非 hub”仅隐含；PRD §6.6.6 中继租约/全局写暂停留给 change 6；矩阵第 21 行移动端通路大部分属 change 9；roadmap change 2 行未写 UX 声明（proposal/tasks/矩阵已记录）。实现验证证据补齐时同步补注，不改规格契约。
7. `specs/local-space-identity/spec.md:7` 严格校验 INFO：因 change 1 尚未归档，目标主 spec 不存在，归档顺序需先归档 change 1 再归档 change 2；本轮不归档。
8. 实现提示：`internal/control/nodes_snapshot_test.go:513-516` 现有测试断言 `SignerKindDevice` 返回 `invalid_read_request`，任务 2.1 接入设备目录读后需调整该断言并保留节点既有规则回归；`Makefile:21` `verify` 目标仍只校验 change 1，任务 6.6 同步更新；`design.md:62` 50ms 撤销检查循环内的目录同步需按上次同步时间/快照状态节流，避免每通道约 20 QPS 控制面请求。

## 实际执行的只读检查

- `openspec validate relay-and-path-fallback --strict`：`Change 'relay-and-path-fallback' is valid`，exit 0，INFO 见上。
- `python3 scripts/openspec_gate.py --repo .`：`lemonade openspec gate passed`，exit 0。
- `sha256_change`：`cfaf0b6c0a9ec13a6ce1833830621680990f6db889221ce9ac4c304971faff6f`，与冻结值一致。
- 依赖/API 只读核对：`flynn/noise@v1.1.0` 存在 `NewCipherSuite`、`HandshakeXX`、`ChannelBinding`、`PeerStatic`、`Config.Random`、`MaxNonce`；`coder/websocket@v1.8.16` 存在 `NetConn`、`SetReadLimit`、`Dial`/`Accept`；`grandcat/zeroconf@v1.0.0` 存在 `RegisterProxy`、`NewResolver.Browse`；`golang.org/x/net/http2` 存在 `AllowHTTP`、`DialTLSContext`、`ReadIdleTimeout`、`PingTimeout`、`ServeConn`。

## 自动批准边界

本记录与 `openspec/approvals/relay-and-path-fallback.tsv` 中的 `auto_approve` 行是用户授权的独立 verifier 自动门禁结论，不是人工批准，不代写 `human_approve`，不伪造人工签名。归档、主规格同步、合并主分支与生产发布仍不在自动授权范围内。
