# LiteMonitor

轻量级 Windows 原生悬浮系统监控小工具，使用 **纯 Go + 原生 Win32** 编写，零第三方依赖、无 WebView2 / Electron 内核，单文件即可运行。

## 核心特性

- **5 项实时指标**：`CPU` / `GPU`（优先直读 `nvml.dll`，不可用时自动回退 Windows PDH）/ `内存` / `上传` / `下载`（`GetIfTable2` 64 位物理网卡计数，过滤回环与 NDIS 过滤驱动避免重复统计）
- **阈值变色**：`<70%` 绿色、`70%–84%` 橙色、`>=85%` 红色
- **极简轻量渲染**：纯 Go SDF 抗锯齿圆角卡片 + Win32 灰度 Alpha 字体合成（避免 Layered Window 上的 ClearType 镂空问题）
- **便捷交互**：
  - 单击 `CPU` / `GPU` / `内存` 行，在悬浮窗旁弹出 Top 8 占用进程卡片（同名多进程自动合并汇总，如 `Antigravity (8)`；平时关闭零开销，点击外部 / `ESC` / `×` / 再次点击即可收起）
  - 单击 `上传` / `下载` 行，一键打开系统资源监视器（`perfmon /res`，无需管理员权限）
  - 左键拖动、松手自动贴边吸附并记忆位置（配置存 `%APPDATA%\LiteMonitor\config.json`）、双击打开任务管理器
- **系统托盘与右键菜单**：
  - 总在最前 / 锁定位置 / 鼠标穿透 / 贴边吸附
  - 透明度预设（100% / 90% / 80% / 65% / 50%）
  - 大小预设（80% / 90% / 100% / 115% / 130% / 150%，亦可在 `config.json` 中自定义 `scale_percent` 范围 `60`–`200`，缩放时自动保持右/底贴边锚点）
  - 打开任务管理器 / 重置位置 / 检查更新 / 开机自启 / 退出
- **无 API 限流双通道自更新**：优先读取 GitHub Releases 静态 CDN `update.json` 清单，404 时降级解析 `/releases/latest` 的 HTTP `302 Location` 重定向；下载后校验 `SHA-256` 并自动替换重启。

## 资源占用对比（Windows 11 + RTX 5060 Ti 实测）

| 指标 | WebView2 类监控工具（示例 MangoDisk） | LiteMonitor |
| :--- | :---: | :---: |
| 进程数 | 9 个（含 8 个 `msedgewebview2.exe`） | **1 个** |
| 常驻内存（WorkingSet） | ~593.5 MB | **~36.5–38.8 MB**（含 `nvml.dll` ~25 MB，程序本体仅 **3.1 MB**） |
| 程序体积 | 55.3 MB | **~2.8 MB**（单文件 EXE） |

## 下载与使用

前往 [Releases](https://github.com/MikeKen-Ken/lite-monitor/releases/latest) 下载 `LiteMonitor-vX.Y.Z-windows-amd64.exe` 直接双击运行即可（如遇 Windows SmartScreen 提示，选择「更多信息 → 仍要运行」）。

## 本地编译与测试

需要 Go 1.24+（仅使用标准库，无需联网拉取依赖）：

```powershell
go vet ./...
go test -v ./...
go build -ldflags="-H=windowsgui -s -w -X main.AppVersion=0.2.0" -o LiteMonitor.exe .
```

## License

MIT © 2026 KenChen
