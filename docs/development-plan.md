# 开放模型配置改造计划

更新时间：2026-12-02
当前状态：进行中；代码已在本地续开发分支提交，尚未推送到 GitHub。

## 目标

移除随应用捆绑的固定模型/API 连接预设，允许用户配置自己的 API 连接（地址、密钥、模型目录）和模型；已存在的模型可编辑，未被引用的模型可删除。升级需保留旧连接、密钥、模型与本机设置，不削弱 sidecar 鉴权。

## 已落地（待最终验证）

- 模型中心和 API 连接设置改为通用配置入口；支持自定义模型增改删，并展示引用以阻止危险删除。
- 新安装不再自动导入固定模型、默认上游或 Agent backbone；升级保留已有模型/连接，旧模型转为用户可管理，旧预设连接解除预设锁定。
- 新增 Agent 五种角色的模型绑定设置接口和界面。
- 用户创建图片/视频模型时创建与模型关联的通用 Agent 工具。
- 模型技术协议字段可编辑；画布相关模型引用字段逐步改为按已配置模型选择。
- 更新中英文 README 和用户文档。

## 当前验证

- 曾通过：`go test ./internal/builtin -count=1`（在最近一轮画布引用策略改动之前）。
- 曾通过：`go test ./internal/http ./internal/agent/... ./internal/db/... ./cmd/sidecar -count=1`（在最近几轮后端改动之前）。
- 曾通过：Web `tsc --noEmit`、Vitest（195 个文件，1634 passed、8 skipped）及 Vite build；需在最终代码上重跑。
- 最近一次 `go test ./internal/http ./internal/builtin ./cmd/sidecar -count=1` 未通过：HTTP 的 Agnes 专用路由测试仍期望 `/connections/agnes` 可用（路由已移除）；builtin 仍有策略快照、初次安装配置期望、锁定配置测试等失败。具体失败见上一会话工具输出/CI；需修正测试与实现后再跑。
- 完整 `go test -race ./...`、`go vet ./...`、最终前端检查未在当前提交上完成。

## 下一步

1. 修正 builtin 的策略快照与测试；核对首次安装模型绑定为空、升级保留用户数据的行为。
2. 更新 Agnes 专用端点测试为移除后的行为，并审计残余固定 Agnes 模型逻辑及 restore-default 接口。
3. 补充模型被历史任务/画布快照引用时不可删除的回归测试，确认引用检查策略和查询边界。
4. 在最终工作树运行 gofmt、Go targeted tests、go vet、race 全测，以及 Web TypeScript/Vitest/build。
5. 检查差异、更新用户/开发文档、提交 PR；不要直接推送 main 或合并。

## 当前 Git 检查点

- 分支：`work/open-model-config`
- 代码检查点：`95c5016 feat(settings): 开放模型与 API 配置`
- 待完成：本计划文件提交、修复测试、最终验证、推送分支并创建 ready PR。
