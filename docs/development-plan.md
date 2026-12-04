# 开放模型配置与桌面媒体改造计划

更新时间：2026-12-04
状态：网页版优先；本分支包含开放模型、服务器模式、图床、Agnes 视频/图像和 Fish Audio TTS，尚未合并到 `main`。

## 目标

移除应用捆绑的固定模型/API 连接预设，允许用户配置自己的 API 连接（地址、密钥、目录）和模型；已有模型可编辑，未被引用的模型可删除。升级需保留旧连接、密钥、模型和本机设置，不削弱 sidecar 鉴权。

优先在网页版交付：Agnes 视频支持文生视频、首尾帧和参考素材模式；本地参考图片可以通过用户配置的 HTTPS 图床发布，视频和音频继续使用对象存储。桌面客户端留待单独决定。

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
- Agnes 视频三模式（`text`/`keyframe`/`reference`）后端权威校验与画布模式选择、不兼容媒体提示已落地。免费图片模型清单包含 `agnes-image-2.0-flash`、`agnes-image-2.1-flash`、`agnes-image-2.5-flash`。
- 模型中心可手动添加 Fish Audio 免费配音，支持 `s3-pro-free` 和旧别名 `s2.1-pro-free`，接收 MP3。「测试连接」只做账户鉴权，不验证合成或免费用量。
- [Windows 网页版便携启动器源码和迁移说明](../packaging/web-portable/README.md)可从仓库获取。含 API Key、项目或素材的本地便携包不入库。
- README、中英文用户文档和教程已更新。

## 视频媒体约定

- Agnes 视频请求支持 `text`、`keyframe`、`reference` 三种模式。
- `keyframe` 使用 `first_frame` / `last_frame`；自动模式下 1 张图作为首帧、2 张图作为首尾帧。
- `reference` 使用图片、视频、音频参考数组；具体数量由模型能力限制决定。Agnes Flash 仅 720P，最多 5 张图片和 3 个音频，不支持视频；基础模型支持更宽的媒体组合。
- 上游需要公网可访问的 HTTPS 媒体地址。未配置图床/对象存储时，本地 `media://` 或回环地址在真正调用上游前拒绝，不产生上游请求。
- 目前应优先保留用户自建模型的自定义协议；内置 Agnes 预设可更新，不能自动改写用户已创建模型。

## 验证结果与已知阻碍

- 网页端类型检查和生产构建通过。全量 Vitest 在 Windows 上限制为最多 4 个 worker、单测超时 15 秒后通过（201 个测试文件，1684 个通过、8 个跳过）；默认 5 秒的全量运行有一个模型中心用例超时，相关定向复跑 40 个用例通过。未更改仓库的默认超时配置。
- 服务端 `go vet ./...` 通过；`generation`、`http`、`models`、`upstream`、`canvasinputs` 和 `cmd/sidecar` 六个受影响包测试通过。当前本机未启用 CGO，未运行竞态检测；GitHub CI 待核。
- Windows x64 网页版启动器已编译，使用独立测试库验证了启动、鉴权与退出。未构建或测试 Tauri 桌面包。
- 自动化验证使用本地模拟服务，未发起真实生成、图床上传或计费请求。

## 后续步骤

1. 在 GitHub CI 验证竞态和平台检查，由非作者、异模型族 verifier 审查当前提交后再评估合并。
2. 桌面客户端是否继续由用户最后决定；优先维护和验证网页版。

## GitHub 检查点

- 分支：[`work/open-model-config`](https://github.com/cglyvip/yimu-studio/tree/work/open-model-config)，不直接推送 `main`。
- 只同步源码、测试和使用说明。个人数据库、API Key、项目素材、会话和带个人数据的 ZIP 均不入库。
- 详细通用流程：见 [project-workflow.md](project-workflow.md)
