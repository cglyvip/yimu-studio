# 开放模型配置与桌面媒体改造计划

更新时间：2026-12-03
状态：进行中；本分支包含开放模型、服务器模式、图床和 Agnes 视频改造，尚未合并到 main。

## 目标

移除应用捆绑的固定模型/API 连接预设，允许用户配置自己的 API 连接（地址、密钥、目录）和模型；已有模型可编辑，未被引用的模型可删除。升级需保留旧连接、密钥、模型和本机设置，不削弱 sidecar 鉴权。

同时完善桌面端视频素材传递：Agnes 视频最终支持文生视频、首尾帧和参考素材模式；本地参考图片可以通过用户配置的 HTTPS 图床发布，视频和音频继续使用对象存储。当前图床链路已接入，Agnes 三模式仍在补齐后端权威校验和画布控件。

## 已实现

- 模型中心与 API 连接页改为通用配置入口；支持自定义模型添加、编辑、删除，并显示引用、拒绝误删。
- 新安装不再自动导入固定模型、默认上游或 Agent backbone；升级保留原模型/连接，将历史模型转为用户可管理，并解除旧连接预设锁。
- 新增 Agent 五种角色模型绑定 API 与设置界面，支持在 Agent 面板切换可用模型。
- 新建图片/视频模型会注册与该模型关联的通用 Agent 工具。
- 模型协议技术字段可编辑；新增 Agnes 视频协议预设和异步轮询配置。
- 新增服务器模式的会话/同源访问支持及开发验证入口。
- 新增图床设置接口和设置页：严格限制 HTTPS `/api/1/upload`，API Key 只写不回显，空 Key 可保留已保存值，连接测试需要明确确认并上传固定小 PNG。
- 图床发布器按 MIME 分流：图片优先 Chevereto，视频和音频回退对象存储；响应严格校验 Chevereto 的 `status_code: 200`、`success.code: 200` 和 HTTPS 图片 URL，禁止跨主机重定向。
- README、中英文用户文档和教程已更新。

## 视频媒体约定

- Agnes 视频请求支持 `text`、`keyframe`、`reference` 三种模式。
- `keyframe` 使用 `first_frame` / `last_frame`；自动模式下 1 张图作为首帧、2 张图作为首尾帧。
- `reference` 使用图片、视频、音频参考数组；具体数量由模型能力限制决定。Agnes Flash 仅 720P，最多 5 张图片和 3 个音频，不支持视频；基础模型支持更宽的媒体组合。
- 上游需要公网可访问的 HTTPS 媒体地址。未配置图床/对象存储时，本地 `media://` 或回环地址在真正调用上游前拒绝，不产生上游请求。
- 目前应优先保留用户自建模型的自定义协议；内置 Agnes 预设可更新，不能自动改写用户已创建模型。

## 验证结果与已知阻碍

- 已通过：`server/internal/imagehost` 图床单元测试；相关服务端 `go vet`；服务端整体 `go build ./...`；前端 `npx tsc --noEmit`；图床 API、图床设置卡片、协议预设和设置菜单测试。
- 前端全量 `npx vitest run`：201 个测试文件中 199 个通过、2 个失败。失败是既有守护测试与设置菜单旧断言，已将菜单断言更新；仍需在最终 head 重跑全量测试。
- `server/internal/http` 定向测试仍有既有 Agnes 旧路由测试因返回 405 失败；需要统一旧测试与当前连接写入路由后再报全绿。
- 本机无法构建 Windows Tauri 桌面包：缺少 Cargo/Rust、MSVC/Windows SDK、cargo-xwin 和 Windows Python 资源。可在具备这些工具的 CI/Windows 构建机运行 `pnpm install --frozen-lockfile`、`bash scripts/prebuild.sh x86_64-pc-windows-msvc` 和 `cargo tauri build --target x86_64-pc-windows-msvc --no-bundle`。
- 未进行任何真实图片/视频生成、图床真实上传或付费 API 请求；测试使用本地模拟 HTTP 服务和内存对象。

## 后续步骤

1. 完成 Agnes 三模式的后端权威输入校验，并补齐画布节点的模式/首尾帧 UI 与不兼容媒体提示。
2. 重跑服务端与前端全量检查，修正当前 head 上剩余的旧路由测试和守护断言。
3. 在具备 Rust/Windows 构建环境的 CI 生成桌面包，验证图床配置和 Agnes 请求链路。
4. 通过非作者、异模型族 verifier 审查当前 head；CI 全绿、分支与 main 同步后再合并。

## GitHub 检查点

- 分支：`work/open-model-config`
- 远端：`origin`（`https://github.com/cglyvip/yimu-studio.git`）
- 本次提交应包含源码、测试和本计划；临时历史/恢复文件（`.session-history.txt`、`.summary-desktop.txt`、`.agnes-protocol-history.txt`、`.desktop-video-history.txt`、`.recover-media-context.txt`）不得提交。
- 详细通用流程：见 [project-workflow.md](project-workflow.md)
