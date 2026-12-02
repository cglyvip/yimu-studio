# 一幕 · yimu-studio

本地优先的 AI 短剧创作画布：在无限画布上把剧本、参考图、生成画面、视频和配音连成一条可执行的创作流水线。

> 一幕基于开源项目 [喵剧AI（tvmao-drama）](https://github.com/qq788538-dotcom/tvmao-drama) 二次开发，遵循 MIT 协议，原始版权归 qq788538-dotcom 所有，详见 [LICENSE](./LICENSE)。

## 它是什么

- **无限画布**：右键添加节点，拖端口连线，素材与生成结果都留在本机。
- **本地优先**：Tauri 桌面壳 + 本地 Go 服务 + SQLite，项目数据不经过第三方服务器。
- **模型可自定义**：设置里的模型中心支持手动添加模型、导入上游目录，并可为单个模型配置协议、独立上游地址与 API Key。
- **可选协议桥接**：可将请求接入用户自行运行的兼容网关；也可直接使用模型中心配置上游，无需固定供应商或预设地址。

## 目录结构

```
web/          React + Vite 前端（画布、设置、模型中心）
server/       Go 本地服务（sidecar）：模型、生成任务、素材、Agent
cli/          命令行工具
src-tauri/    Tauri 2 桌面壳（窗口、文件、数据目录）
seed/         配置初始化与历史数据格式（不再自动导入固定模型）
bridge/       可选的本地协议桥接工具（真实密钥应留在本机设置中）
```

## 开发

```bash
pnpm install --frozen-lockfile
pnpm --dir web dev          # 前端开发服务器
pnpm --dir web test         # 前端测试
cd server && go test ./...  # 后端测试
```

桌面端开发需要 Rust、Tauri CLI 与本机 C++ 生成工具：

```bash
bash scripts/prebuild.sh <target-triple>
cargo tauri dev
```

## 构建 Windows 桌面版

仓库内置 GitHub Actions 工作流 `.github/workflows/build-windows.yml`。推送到 `main` 或手动触发后，云端会编译并产出 Windows 压缩包到 Actions 的 Artifacts，本地无需安装 Rust 与 Visual Studio。

本地构建（需 Rust + MSVC）：

```bash
bash scripts/prebuild.sh x86_64-pc-windows-msvc
cargo tauri build --target x86_64-pc-windows-msvc --no-bundle
```

## 配置模型

1. 打开「设置 → 模型中心」，选择「添加 API 连接」，填写连接名称、上游 API Base URL、模型目录路径（默认 `/v1/models`）和 API Key。目录支持的连接可导入模型；也可以手动填写实际的 Model ID、显示名与模型类型。
2. 在模型配置中指定连接或独立的 Base URL/API Key，并填写服务端需要的协议与请求路径。不同供应商对 OpenAI 兼容协议的支持并不相同；模型能从目录列出，不代表它的图片、视频等接口一定兼容。
3. 文本 Agent 角色可从已配置的文本模型中单独选择；不需要使用 Agent 时可不配置。
4. Agnes 可通过普通 API 连接配置；仓库不提供 Agnes 专用内置端点、预设密钥或默认模型。

新安装不会自动添加模型、默认 API 上游或 Agent 模型。升级会保留已有模型、连接、凭证及其引用，迁移不应覆盖用户配置；旧安装中已保存的预设会作为现有连接保留，用户可自行编辑或删除。

**安全提示：**API Key 属于秘密，仅在本机应用设置中配置；不要把真实密钥写入源码、版本库、截图或问题报告。只连接可信的上游服务；配置独立上游时，服务端会将该模型请求发送到你指定的地址。

## 许可与致谢

本项目以 MIT 协议发布，原始项目的版权声明保留在 [LICENSE](./LICENSE) 中；二次开发部分的修改同样以 MIT 协议提供。
