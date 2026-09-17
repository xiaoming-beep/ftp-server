# Task List: ftps-server

计划背景见 [plan.md](plan.md)，需求见 [SPEC.md](../SPEC.md)。按依赖顺序执行，每 2-3 个任务一个检查点。

## Phase 1: 骨架与明文 FTP

### Task 1: 工程骨架 + 参数层 ✅
- [ ] go.mod（go ≥1.24，三个依赖占位）、`cmd/ftps-server/main.go`（解析→校验→打印配置退出）
- [ ] `internal/config`：全部 flags（path/port/rw-ro/user/passwd/anonymous/cert/key/hostkey/sftp-port/pasv-range）+ `Validate()`（表驱动）
- Acceptance: `-user`/`-passwd` 缺一退出码 2；`-rw -ro` 同给报错；`-path` 不存在报错；匿名与账号互斥语义明确
- Verify: `go build ./... && go test ./internal/config/`
- Files: go.mod, cmd/ftps-server/main.go, internal/config/config.go, internal/config/config_test.go
- 规模: S

### Task 2: vfs 沙箱文件系统 ✅
- [ ] `internal/vfs`：os.OpenRoot 封装（Open/Stat/ReadDir/Create/MkdirAll/Remove/Rename…）+ ReadOnly 强制 + 统一 `/` 路径语义
- [ ] 单测：正常读写、`..` 逃逸拒绝、符号链接逃逸拒绝、`-ro` 拒写（平台相关用例 t.Skip）
- Acceptance: 任何调用无法触达根目录之外；只读模式下所有写操作返回 permission denied
- Verify: `go test ./internal/vfs/`
- Files: internal/vfs/vfs.go, internal/vfs/vfs_test.go
- 依赖: 1
- 规模: S

### Task 3: FTP 明文通路（第一个可用的垂直切片）✅
- [ ] `internal/ftp`：MainDriver（GetSettings/AuthUser/GetTLSConfig 暂返回错误）+ afero 适配器包 vfs + 账号认证
- [ ] main 装配：`-port` 起服务、日志、Ctrl+C 退出
- [ ] 集成测试（jlaffaye/ftp 连 127.0.0.1 随机端口）：登录/上传/下载/列表/CWD、`-ro` 上传被拒（550）、SITE 命令被拒、错误密码被拒
- Acceptance: 真实 FTP 客户端语义完整走通一条命令启动
- Verify: `go test ./internal/ftp/... && go build -o ftps-server.exe ./cmd/ftps-server`
- Files: internal/ftp/driver.go, internal/ftp/aferofs.go, internal/ftp/auth.go, internal/ftp/ftp_test.go, cmd/ftps-server/main.go
- 依赖: 2
- 规模: M

### Checkpoint 1（Foundation）✅
- [x] `go vet ./... && gofmt -l .` 干净；全量测试绿
- [x] 手工：二进制启动后 curl 作为 FTP 客户端下载成功（FileZilla 人工验收留到 Task 10 统一做）

## Phase 2: 加密层

### Task 4: tlsconf 证书与主机密钥 ✅
- [ ] `internal/tlsconf`：`-cert/-key` PEM 加载；缺省内存自签（ECDSA P-256，带 SAN）；`-hostkey` 加载或 ED25519 生成并持久化 `os.UserConfigDir()/ftps-server/hostkey`（0600，幂等）
- [ ] 单测：生成→重读指纹一致、显式路径优先、损坏文件明确报错、匿名下不生成密钥
- Acceptance: 重启后主机密钥不变；TLS 证书不落盘
- Verify: `go test ./internal/tlsconf/`
- Files: internal/tlsconf/tlsconf.go, internal/tlsconf/hostkey.go, internal/tlsconf/tlsconf_test.go
- 依赖: 1
- 规模: M

### Task 5: FTPS 接线 ✅
- [ ] GetTLSConfig 返回 tlsconf 结果；AUTH TLS 升级启用
- [ ] 集成测试：同一端口明文 FTP 与显式 FTPS 并存；FTPS 会话上传下载；证书模式三种（自签/外部/无 TLS 需求）
- Acceptance: FileZilla 可用"要求显式 FTP over TLS"连上
- Verify: `go test ./internal/ftp/...`
- Files: internal/ftp/driver.go, internal/ftp/ftp_test.go
- 依赖: 3, 4
- 规模: S

### ✅ Checkpoint 2（加密）
- [ ] 全量测试绿；手工：FileZilla 明文 + 显式 FTPS 同端口双验证

## Phase 3: SFTP 与单端口嗅探（核心诉求）

### Task 6: SFTP 服务端（先独立端口）✅
- [ ] `internal/sftp`：x/crypto/ssh 服务端——仅 password 认证、仅 `sftp` subsystem，session/exec/其他请求一律拒绝；NewRequestServer + Handlers 适配 vfs
- [ ] 独立监听 `-sftp-port` 先跑通
- [ ] 集成测试（ssh + pkg/sftp 客户端）：登录/上传/下载/列目录/删除、`-ro` 拒写、exec 请求被拒、错误密码被拒
- Acceptance: WinSCP 语义的 SFTP 在独立端口完整可用
- Verify: `go test ./internal/sftp/...`
- Files: internal/sftp/sftp.go, internal/sftp/handlers.go, internal/sftp/sftp_test.go
- 依赖: 2, 4
- 规模: M

### Task 7: mux 首包嗅探 + 三协议同端口 ✅
- [ ] `internal/mux`：真实监听 + `bufio` 预读嗅探（`SSH-` 前缀 → sftp 队列；超时/其他 → ftp 队列；回灌已读字节）；两个 queuedListener 实现 net.Listener
- [ ] `Settings.Listener` 注入 ftpserverlib（显式验证注入后行为）；sftp 侧逐连接处理
- [ ] 集成测试：明文 FTP、显式 FTPS、SFTP **并发**连同一端口互不干扰；`-sftp-port` 独立监听仍可用；FTP 横幅延迟 ≤ 嗅探窗口
- Acceptance: SPEC 成功标准 #1、#2 达成
- Verify: `go test ./internal/mux/... && go test ./internal/server/...`
- Files: internal/mux/mux.go, internal/mux/mux_test.go, internal/server/server.go, cmd/ftps-server/main.go
- 依赖: 5, 6
- 规模: M

### ✅ Checkpoint 3（核心诉求达成）
- [ ] 全量测试绿；手工：FileZilla(FTP+FTPS) 与 WinSCP(SFTP) 同时连 21 端口成功

## Phase 4: 契约完备与打磨

### Task 8: 匿名模式 ✅
- [ ] AuthUser 全通过（任意凭据）；SFTP 整体不启动（不生成主机密钥）；`-sftp-port` 忽略 + 警告日志
- [ ] 集成测试：任意用户名/密码登录成功、账号模式拒绝匿名、SFTP 端口确认关闭
- Acceptance: SPEC 成功标准 #7 达成
- Verify: `go test ./internal/server/...`
- Files: internal/ftp/auth.go, internal/server/server.go, internal/server/server_test.go
- 依赖: 7
- 规模: S

### Task 9: 参数收口 + 日志 + 优雅退出 + README ✅
- [ ] `-pasv-range` 接 PasvPortGetter；日志统一中文一行（连接/认证成败/传输摘要，绝无密码）；SIGINT/SIGTERM 优雅退出；README（用法、Linux 特权端口说明、嗅探兼容性说明）
- Acceptance: SPEC 对外契约表全部生效；日志无敏感信息
- Verify: `go build && go test ./...` + 启停进程验证优雅退出
- Files: internal/config/config.go, internal/ftp/driver.go, internal/sftp/sftp.go, cmd/ftps-server/main.go, README.md
- 依赖: 7
- 规模: S

### Task 10: 交叉编译 + 手工验收 ✅
- [ ] GOOS=windows/linux/darwin 三平台编译冒烟；按 SPEC 成功标准 #1-#9 逐条核对；`gofmt -l .`/`go vet`/全量测试终检
- Acceptance: SPEC 成功标准全绿
- Verify: 三平台二进制产出 + 手工验收清单（FileZilla/WinSCP）
- Files: 无新代码（仅修复发现的问题）
- 依赖: 8, 9
- 规模: S

### ✅ Checkpoint: Complete
- [ ] 全部 10 任务完成；SPEC 成功标准逐条验证通过；Boundaries 三层红线无一违反
