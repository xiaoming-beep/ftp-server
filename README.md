# ftps-server

跨平台命令行文件服务器：**一个端口同时提供 FTP、显式 FTPS（AUTH TLS）、SFTP；匿名模式还提供浏览器 HTTP 只读访问，账号模式关闭 HTTP**。
单二进制、无界面、一条命令启动。只有文件管理能力，没有任何命令执行通道。

```bash
ftps-server -path ./ -port 21 -rw -user admin -passwd 123456
```

启动后：
- **FTP / 显式 FTPS**：FileZilla、Windows 资源管理器、`curl` 等连 `-port` 端口
- **SFTP**：WinSCP、OpenSSH `sftp` 命令连同一个 `-port` 端口
- **浏览器（仅匿名模式）**：直接打开 `http://<主机>:21/` 浏览目录、预览图片/文本/PDF、点击下载
- 客户端连上后服务器按首包自动识别协议（详见下文"单端口嗅探"）

## 认证模式

| 传参方式 | 行为 |
|---|---|
| `-user` + `-passwd` | 账号模式：FTP/FTPS/SFTP 可用，**HTTP 关闭**（浏览器不能访问） |
| 不传 `-user`/`-passwd`（或显式 `-anonymous`） | **匿名模式**：FTP/FTPS 任意凭据可登录，浏览器免认证访问 HTTP；**SFTP 完全禁用** |
| 只给其一 | 启动报错（半套账号视为配置错误） |

## 构建

需要 Go ≥ 1.27.5。

```bash
go build -o ftps-server.exe ./cmd/ftps-server   # Windows
GOOS=linux   GOARCH=amd64 go build -o ftps-server ./cmd/ftps-server
GOOS=darwin  GOARCH=arm64 go build -o ftps-server ./cmd/ftps-server
```

## 参数

| Flag | 默认 | 说明 |
|---|---|---|
| `-path` | `./` | 服务根目录；**不存在时自动创建**（含父目录） |
| `-port` | `21` | FTP/FTPS/SFTP 共用端口（嗅探分发） |
| `-rw` / `-ro` | `-rw` | 读写（默认）/ 只读；只能给一个 |
| `-user` / `-passwd` | — | 账号模式：两者必须同时提供 |
| `-anonymous` | `false` | 匿名模式：任意用户名/密码可登录；**SFTP 完全禁用** |
| `-cert` / `-key` | — | FTPS 证书/私钥（PEM）；缺省自动内存自签 |
| `-hostkey` | — | SSH 主机密钥（PEM）；缺省生成后持久化（见下文） |
| `-sftp-port` | `0`（关） | 可选独立 SFTP 端口，给不配合嗅探的 SSH 客户端留退路 |
| `-pasv-range` | 随机 | FTP 被动模式数据端口范围，如 `60000-60100` |
| `-authlog` | `auth-failures.log` | 登录失败审计日志（JSON 行，记录协议/IP/账号/**密码原文**）；置空关闭；匿名模式无认证失败、不写此文件 |

账号模式与匿名模式二选一：`-anonymous` 不能与 `-user`/`-passwd` 同用；都不给则启动报错。

## 使用示例

```bash
# 账号模式，读写（默认）
ftps-server -path D:\share -port 2121 -user admin -passwd 123456

# 只读共享
ftps-server -path ~/public -port 2121 -ro -user viewer -passwd 123

# 不设密码 = 匿名模式（任意凭据可登录，SFTP 禁用，浏览器免认证）
ftps-server -path ./ -port 2121

# 匿名 + 可写（内网信任环境）
ftps-server -path ./ -port 2121 -anonymous -rw

# 额外开一个独立 SFTP 端口 + 限定 FTP 被动端口范围
ftps-server -path ./ -port 21 -user admin -passwd 123456 -sftp-port 990 -pasv-range 60000-60100
```

## 单端口嗅探的原理与边界

SSH 客户端（OpenSSH、WinSCP、PuTTY 等）连上后**立即**发送 `SSH-` 版本横幅；
浏览器/HTTP 客户端**立即**发送 `GET ...` 请求行（仅匿名模式启用 HTTP）；FTP 客户端则静默等待服务器的
`220` 横幅。服务器利用这一点：接受连接后等首包（默认窗口 1 秒，见 `internal/mux`）——
`SSH-` 开头交给 SFTP，匿名模式下 HTTP 方法开头交给 HTTP，其余交给 FTP；账号模式下不启动 HTTP，已识别为 HTTP 的请求会被直接断开。

- 代价：FTP 客户端每个新连接会多等约 1 秒才收到横幅
- 边界：极少数"等服务器先发言"的 SSH 客户端会被当成 FTP；此时请用 `-sftp-port` 走独立端口
- 浏览器早已移除 ftp:// 协议（Chrome 88+ / Firefox 90+），所以匿名模式的浏览器访问走的是同端口的 HTTP

## 证书与主机密钥

- **FTPS**：显式 TLS（客户端发 `AUTH TLS` 升级），明文与加密会话共存同一端口。
  未提供 `-cert/-key` 时自动生成内存自签证书（不落盘），客户端会提示"证书不受信任"，属预期。
- **SFTP 主机密钥**：缺省自动生成 ED25519 密钥并持久化到
  `%AppData%\ftps-server\hostkey`（Windows）或 `~/.config/ftps-server/hostkey`（Unix），
  重启后指纹不变，客户端不会反复报"主机密钥已变更"。
  也可用 `-hostkey` 指定自己的密钥文件（不存在时会在该路径生成）。

## 安全边界

- **无命令执行**：FTP 的 SITE 系列命令全部禁用；SSH 侧仅开放 sftp 子系统，
  exec/shell/pty 等请求一律拒绝
- **HTTP 只读且仅匿名模式启用**：浏览器访问仅支持 GET/HEAD，无法上传、删除或改名；账号模式下 HTTP 服务完全不启动，已识别的 HTTP 请求会被直接断开
- **防爆破黑名单**（默认开启）：同一 IP 连续认证失败 5 次（FTP/SFTP 任一口）即封禁 10 分钟；
  封禁期内再错会顺延；认证成功清零计数；纯内存、重启即清。
  注意 IP 级封禁不区分账号——自己连错 5 次也会被锁 10 分钟，封禁期内即使密码正确也无法登录
- **路径沙箱**：所有文件访问经 `os.OpenRoot` 沙箱，`..`、绝对路径、符号链接均无法逃出 `-path` 根目录
- **只读即真只读**：`-ro` 在文件系统层强制，而非仅协议层拒绝
- **匿名模式禁用 SFTP**：`-anonymous` 模式下 SFTP 整个不启动（不生成主机密钥、不开端口）
- 日志分两路：标准日志记录连接与认证成败（含来源 IP），**不记录密码**；
  账号模式另有 `-authlog` 登录失败审计日志（无论失败时是否已处于封禁期都会记录，
  含尝试的 IP/账号/密码原文）。该文件权限 0600、含敏感口令，**不要放在 `-path` 根目录内**
  （放进去服务器会打警告，因为可被客户端下载）

## 常见问题

- **Linux 下 21 端口启动失败**：低于 1024 的端口需要特权。要么 `sudo` 运行，
  要么换个高端口，要么 `sudo setcap cap_net_bind_service=+ep ./ftps-server`。
- **防火墙/映射场景 FTP 传不了文件**：FTP 被动模式需要数据端口可入站，
  用 `-pasv-range 60000-60100` 固定范围并在防火墙/映射里放行。
- **FileZilla 连不上 SFTP**：确认协议选 SFTP（端口同 FTP）；老客户端可改用 `-sftp-port`。
- **账号模式浏览器打不开**：这是预期行为，账号模式已关闭 HTTP；匿名模式才提供浏览器只读访问。需要认证时请使用 FTP/FTPS/SFTP 客户端。
