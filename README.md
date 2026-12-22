# LiteMonitor

轻量级 Windows 原生悬浮系统监控小工具，使用 **纯 Go + 原生 Win32** 编写，零第三方依赖、无 WebView2 / Electron 内核，单文件即可运行。

## v0.4.1 核心特性

- **5 项实时指标 + 对齐 Win11 任务管理器口径**：
  - `CPU`：优先使用 PDH `\Processor Information(_Total)\% Processor Utility`（与 Win11 任务管理器同源，包含睿频倍率；不可用时自动回退 `GetSystemTimes`）
  - `GPU`：优先直读 `nvml.dll` 取核心 `SM` 与编解码器 `NVENC`/`NVDEC` 最大值（与任务管理器多引擎口径一致，支持温度、显存与型号简称；不可用时自动回退 Windows PDH）
  - `内存` / `上传` / `下载`（`GetIfTable2` 64 位物理网卡计数，过滤回环与虚拟 TUN 隧道避免代理流量重复统计）
  - 顶部 1px 高光边缘、垂直渐变玻璃底板、细微进度条、矢量 `↑`/`↓` 箭头与发丝分割线
  - 悬停行柔和胶囊高亮 + 手型光标，激活行左侧高亮指示条
- **4 套精选主题**（托盘右键 → `主题` 即时切换，主卡与详情弹窗同步刷新）：
  - `深邃玻璃（默认）`（`obsidian`）
  - `经典灰卡`（`slate`）
  - `极夜纯黑`（`midnight`）
  - `浅色磨砂`（`light`）
- **应用内 4 标签详情弹窗（点击网络行不再跳转系统资源监视器）**：
  - 点击任意指标行（`CPU` / `GPU` / `内存` / `上传` / `下载`）弹出精致详情窗，支持在弹窗内无缝切换 `CPU` | `GPU` | `内存` | `网络` 四个标签
  - **实时摘要 + 30 秒趋势 Sparkline**：`CPU` 显示核心数与曲线；`GPU` 显示型号简称、温度、显存与曲线；`内存` 显示已用/总 GB 与曲线；`网络` 显示上行/下行双色自适应趋势曲线
  - **可滚动 Top 50 占用进程列表（单屏 12 行）**：同名多进程自动合并汇总（如 `chrome (14)`），支持鼠标滚轮顺畅翻阅最多 50 项并带极细滚动条与当前区间提示；**右键任意进程行**支持「打开文件位置」与「复制进程名」
  - **网络活动页**：普通权限下零提权展示活跃 TCP/UDP 连接数；可选点击「开启单进程网速(管理员)」通过 UAC 提权重启并按需启用 ETW 实时单进程速率（关闭弹窗或切换标签立即停止，平时零开销），并保留手动「资源监视器」快捷按钮
- **便捷交互与托盘菜单**：
  - 左键拖动、松手自动贴边吸附并记忆位置（配置存 `%APPDATA%\LiteMonitor\config.json`）、双击打开任务管理器
  - 总在最前 / 锁定位置 / 鼠标穿透 / 贴边吸附 / 透明度（100%–50%）/ 大小（70% 极小–150%，默认基准 `118×128`，自定义 `60`–`200`）/ **独立字体大小**（85%–135%，配置 `font_scale_percent` 范围 `80`–`145`，支持小卡片配大字体且小字号带伽马锐化增强）/ 主题 / 检查更新 / 开机自启 / 退出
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
go build -ldflags="-H=windowsgui -s -w -X main.AppVersion=0.4.1" -o LiteMonitor.exe .
```

## License

MIT © 2026 KenChen
