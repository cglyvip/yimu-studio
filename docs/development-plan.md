# 开放模型配置与桌面媒体改造计划

更新时间：2026-12-04
状态：进行中；本分支包含开放模型、服务器模式、图床和 Agnes 视频/图像改造，尚未合并到 main。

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
- Agnes 免费预设入口已恢复：`POST /api/v1/settings/connections/agnes` 路由补回（曾误删），模型中心的「配置 Agnes」抽屉接回国内/国际站 Key 池与免费试用确认状态。
- Agnes 图像模型改用官方档位：服务端新增 `agnes_schema.go` 档位/比例元数据，历史默认协议读取时兼容补齐；前端 `resolveImageSize` 与服务端同契约，原生档位取 `dimensions` 精确像素。
- 图床错误处理收口：脱敏后保留 `errors.Is/As` 错误链（取消/超时语义不丢），错误文案压平换行防日志伪造。
- Agnes 视频三模式（`text`/`keyframe`/`reference`）后端权威校验与画布模式选择、不兼容媒体提示已落地。
- README、中英文用户文档和教程已更新。

## 视频媒体约定

- Agnes 视频请求支持 `text`、`keyframe`、`reference` 三种模式。
- `keyframe` 使用 `first_frame` / `last_frame`；自动模式下 1 张图作为首帧、2 张图作为首尾帧。
- `reference` 使用图片、视频、音频参考数组；具体数量由模型能力限制决定。Agnes Flash 仅 720P，最多 5 张图片和 3 个音频，不支持视频；基础模型支持更宽的媒体组合。
- 上游需要公网可访问的 HTTPS 媒体地址。未配置图床/对象存储时，本地 `media://` 或回环地址在真正调用上游前拒绝，不产生上游请求。
- 目前应优先保留用户自建模型的自定义协议；内置 Agnes 预设可更新，不能自动改写用户已创建模型。

## 验证结果与已知阻碍

- 前端当前 head 全量通过：`npx tsc --noEmit`、`npx vitest run`（201 文件 1682 通过 8 跳过）、`npx vite build`。含 Agnes 连接入口、图像档位、视频模式相关新测试。
- 服务端检查（gofmt / go vet / go test -race）本机缺 Go 1.26 未运行，按用户决定推分支交给 GitHub CI 验证；`fix/agnes-image-dimensions` 与本分支服务端改动已合并为本分支单个 commit 序列。
- 本机无法构建 Windows Tauri 桌面包：缺少 Cargo/Rust、MSVC/Windows SDK、cargo-xwin 和 Windows Python 资源。可在具备这些工具的 CI/Windows 构建机运行 `pnpm install --frozen-lockfile`、`bash scripts/prebuild.sh x86_64-pc-windows-msvc` 和 `cargo tauri build --target x86_64-pc-windows-msvc --no-bundle`。
- `scripts/lib/ratchet-browser-mode.test.mjs` 在本机 2 个子用例失败（launcher 进程行为），与本分支改动无关；其余脚本测试通过。CI Linux 环境结果待核。
- 未进行任何真实图片/视频生成、图床真实上传或付费 API 请求；测试使用本地模拟 HTTP 服务和内存对象。

## 后续步骤

1. CI 全绿后，由非作者、异模型族 verifier 审查当前 head；分支与 main 同步后再合并。
2. 桌面客户端（Tauri 打包）是否继续由用户最后决定；网页版功能已先行落地。
3. 服务端全量 `go test -race ./...` 结果以 CI 为准，如有个别既有失败按日志分类处理。

## GitHub 检查点

- 分支：`work/open-model-config`（最新 `fd8efae`，已推送）
- 远端：`origin`（`https://github.com/cglyvip/yimu-studio.git`）
- 会话/恢复临时文件已加入 `.gitignore`，不得提交。
- 详细通用流程：见 [project-workflow.md](project-workflow.md)
