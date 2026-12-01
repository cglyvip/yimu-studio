# 一幕 · yimu-studio

本地优先的 AI 短剧创作画布：在无限画布上把剧本、参考图、生成画面、视频和配音连成一条可执行的创作流水线。

> 一幕基于开源项目 [喵剧AI（tvmao-drama）](https://github.com/qq788538-dotcom/tvmao-drama) 二次开发，遵循 MIT 协议，原始版权归 qq788538-dotcom 所有，详见 [LICENSE](./LICENSE)。

## 它是什么

- **无限画布**：右键添加节点，拖端口连线，素材与生成结果都留在本机。
- **本地优先**：Tauri 桌面壳 + 本地 Go 服务 + SQLite，项目数据不经过第三方服务器。
- **模型可自定义**：设置里的模型中心支持基于兼容模板新增自定义模型，并可为单个模型配置独立上游地址与 API Key。
- **可选协议桥接**：`agnes_bridge.py` 可把本地 New API 风格请求转换到 Agnes 等上游，支持多网关与多 Key 轮换。

## 目录结构

```
web/          React + Vite 前端（画布、设置、模型中心）
server/       Go 本地服务（sidecar）：模型、生成任务、素材、Agent
cli/          命令行工具
src-tauri/    Tauri 2 桌面壳（窗口、文件、数据目录）
seed/         内置模型与配置种子
bridge/       本地协议桥接与上游配置（含明文 API Key，仓库为私有）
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

1. 打开「设置 → 模型中心」，填写全局上游地址（兼容 New API 协议，不带 `/v1`）与 API Key。
2. 新增模型时，选择同协议的已有模型作为模板，创建后再为它单独配置上游。
3. 使用协议差异较大的上游时，先启动本地桥接 `python bridge/agnes_bridge.py`，再把上游地址指向 `http://127.0.0.1:8765`。

> ⚠️ `bridge/agnes_bridge_config.json` 里保存的是**明文 API Key**，仅因为本仓库设为私有。不要把该文件或仓库转为公开；一旦公开需立即到上游平台吊销并轮换这些 Key。

## 许可与致谢

本项目以 MIT 协议发布，原始项目的版权声明保留在 [LICENSE](./LICENSE) 中；二次开发部分的修改同样以 MIT 协议提供。
