# Implementation Plan: ftps-server

## Overview

按 SPEC.md 实现单端口 FTP/FTPS/SFTP 命令行服务器。四个阶段垂直切片：明文 FTP 走通 → 加密层 → SFTP 与单端口嗅探（核心诉求）→ 契约完备与打磨。每阶段以可运行、可验证的状态收尾。

依赖版本（已核实 goproxy.cn，2026-09-16）：`ftpserverlib v0.32.4`、`pkg/sftp v1.13.11`、`x/crypto v0.57.0`。

## Architecture Decisions

- **mux 用 queuedListener 注入，不改库**。已核实 ftpserverlib 的 `Settings.Listener` 接受外部 listener。mux 持有真实监听，对每条连接做首包嗅探（`bufio.Reader` 预读），`SSH-` 前缀推进 sftp 队列，超时/其他推进 ftp 队列；两个队列各实现 `net.Listener`。SFTP 侧 `NewRequestServer(rwc, handlers)` 逐连接处理，天然适配。
- **vfs 单实现 + 两个协议适配器**。FTP 层 ClientDriver 是 `afero.Fs`（库的硬依赖），SFTP 层是 `pkg/sftp` 的 Handlers——各写一个薄适配器包住同一个 vfs（os.OpenRoot 沙箱 + 读写开关）。沙箱与 -ro 强制只存在于 vfs 一处。
- **SFTP 极简 SSH 服务端**：仅 password 认证（账号模式），仅注册 `sftp` subsystem；session/exec/port-forward 请求一律拒绝（满足"无命令执行"红线）。
- **证书策略**：TLS 证书自签仅内存；SSH 主机密钥持久化到 `os.UserConfigDir()/ftps-server/hostkey`（唯一落盘密钥），保证客户端指纹稳定。
- **go.mod** 声明依赖允许的最低 Go 版本（≥1.24，os.OpenRoot 所需），本机 1.27 编译。
- 注：afero 是 ftpserverlib 的传递依赖，随库引入，不算新增第三方选择。

## 已核实的关键 API（2026-09-16，源码级核对）

| 事实 | 来源 |
|---|---|
| `MainDriver`: GetSettings / ClientConnected / AuthUser / GetTLSConfig | driver.go:17 |
| `ClientDriver` = `afero.Fs` | driver.go:77 |
| `Settings.Listener net.Listener`（可选外部监听器） | driver.go:344 |
| `Settings.PassiveTransferPortRange PasvPortGetter` | driver.go:350 |
| SITE 默认禁用（"SITE support is disabled"）+ `Settings.DisableSite` | handle_misc.go:64 |
| `sftp.NewRequestServer(rwc io.ReadWriteCloser, h Handlers, ...)` | request-server.go:79 |

## Task List（详见 tasks/todo.md）

| # | 任务 | 规模 | 依赖 |
|---|---|---|---|
| 1 | 工程骨架 + config 全 flags 与校验 | S | — |
| 2 | vfs：OpenRoot 沙箱 + 读写开关 | S | 1 |
| 3 | FTP 明文通路 + afero 适配 + 集成测试 | M | 2 |
| 4 | tlsconf：自签证书 + 主机密钥持久化 | M | 1 |
| 5 | FTPS 接线（AUTH TLS 同端口并存） | S | 3, 4 |
| 6 | sftp：SSH 服务端 + Handlers 适配 + 独立端口 | M | 2, 4 |
| 7 | mux：首包嗅探 + queuedListener + 三协议同端口 | M | 5, 6 |
| 8 | 匿名模式（禁 SFTP、警告 -sftp-port） | S | 7 |
| 9 | pasv-range、日志、优雅退出、README | S | 7 |
| 10 | 交叉编译冒烟 + 手工验收清单 | S | 8, 9 |

## Risks and Mitigations

| 风险 | 影响 | 缓解 |
|---|---|---|
| 嗅探误判"等服务器先发横幅"的 SSH 客户端 | 中 | 嗅探窗口为可调常量（默认 ~3s）；`-sftp-port` 退路内建；README 写明 |
| afero.Fs 全接口适配遗漏方法 | 中 | 未支持的语义（Chmod/Chtimes 部分）返回明确错误；接口全方法过一遍测试 |
| `Settings.Listener` 注入后 ListenAddr 是否仍被校验 | 低 | Task 7 显式验证点；不行则监听 127.0.0.1:0 占位 |
| os.OpenRoot 平台差异（Windows/Unix symlink、权限） | 低 | 平台相关单测用 `t.Skip` 条件跳过；核心路径三平台语义一致 |
| 本机无 cgo，`-race` 不可用 | 中 | 设计上协议间无共享可变状态；vet + 全量集成测试兜底；CI/Linux 可补 -race |
| Linux 特权端口 21 | 低 | README 注明需 root / sysctl / 高端口 |
| 中文文件名编码 | 低 | 按 UTF-8；集成测试含中文文件名用例 |

## Open Questions

- 嗅探窗口默认值（暂定 3s，代码内常量可调）——不阻塞实现。
