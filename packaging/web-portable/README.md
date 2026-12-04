# Windows 网页版便携包

适用于 Windows 10/11（x64）。便携包用本地浏览器访问，不需要安装 Go、Node.js 或 Tauri。GitHub 中只有启动器源码与说明，不包含个人数据或已配置的密钥。

## 使用现成的便携包

1. 将 ZIP 完整解压到可写目录，双击 `Start-Yimu-Web.exe`，不要在 ZIP 预览窗口里直接运行。
2. 默认浏览器会打开本地网页。启动器只监听本机 `127.0.0.1`，优先使用 `5188`，端口被占用时会另选端口。每次启动都会生成新的本机访问令牌。
3. 使用时保持启动窗口打开；退出时按 `Ctrl+C` 并等后端退出。只关闭浏览器不等于退出。

`data/data.db` 保存项目、设置、模型与连接配置，`data/media/` 保存本地素材。迁移时先停止源网页版服务，再复制整个 `data/`。目标电脑已有项目时，另选一个解压目录，不要覆盖原库。在线模型和图床仍需要网络及有效凭据；脚本节点需要 Python，部分媒体处理需要 FFmpeg。

**带个人数据的副本不要上传 GitHub 或公开分享**：即使数据库保留应用加密，也包含 API Key、设置与项目内容。不要将浏览器会话文件、日志或 `.env` 放入发布产物。

## 从源码构建便携包

在仓库根目录，用 Windows PowerShell 和仓库开发指南规定的 Go、Node.js、pnpm 版本执行：

```powershell
pnpm install --frozen-lockfile
pnpm --dir web build

$bundle = Join-Path $PWD 'out\Yimu-Web-Portable'
if (Test-Path -LiteralPath $bundle) { throw '请为新便携包选一个不存在的目录' }
New-Item -ItemType Directory -Force $bundle | Out-Null
$env:CGO_ENABLED = '0'
$env:GOOS = 'windows'
$env:GOARCH = 'amd64'
go -C server build -trimpath -o (Join-Path $bundle 'sidecar.exe') ./cmd/sidecar
go build -trimpath -o (Join-Path $bundle 'Start-Yimu-Web.exe') ./packaging/web-portable/launcher_windows.go
Copy-Item -Recurse web/dist (Join-Path $bundle 'web')
Copy-Item LICENSE (Join-Path $bundle 'LICENSE.txt')
Copy-Item packaging/web-portable/README.md (Join-Path $bundle '使用说明.md')
```

封装前，确保目录中有 `web/index.html`、两个 `.exe` 与 `data/data.db`。如果是迁移个人配置，停止源网页版后，把它的 `data.db` 和 `media/` 复制到便携目录的 `data/`。

如果需要空白库，可以在没有其他网页验证实例运行时，从仓库根目录执行 `node web/start-dev-session.mjs --port 5191 --sidecar (Join-Path $bundle 'sidecar.exe')`。不传 `--data-dir`，脚本会初始化独立的临时目录。等待就绪后按 `Ctrl+C` 退出，再把终端显示的临时目录中的 `data.db` 和 `media/` 复制到便携目录的 `data/`。公开分发只能使用新初始化的空白库，不能使用个人库。
