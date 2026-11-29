# Forward-Go API 契约（v2）

所有 REST 接口前缀 `/api`，JSON 收发，UTF-8。时间统一用 Unix 秒（整数）。流量单位统一为字节（int64）。

## 通用
- 鉴权：除第 1–2 节列出的公开认证接口与 `/api/agent/ws` 外，都要 `Authorization: Bearer <jwt>`。JWT 有效期 7 天，HS256，密钥由环境变量 `JWT_SECRET` 提供（未设置则首次启动随机生成并存库）。
- 成功：HTTP 2xx，直接返回资源 JSON（不包 `data` 壳）。
- 失败：HTTP 4xx/5xx，body `{"error": "人类可读的中文错误信息"}`。会话失效时返回 401；备份的再次认证失败也可能返回 401，应另行确认会话。
- 列表接口直接返回数组。

## 鉴权
### POST /api/auth/login
req `{"username":"admin","password":"..."}` → `{"token":"<jwt>","expires_at":1767000000}`
- 管理员由首次注册创建；已有数据库的管理员保持不变。登录、注册、重置、改密与备份密码确认共用失败限速。

### POST /api/auth/password
req `{"old_password":"...","new_password":"..."}` → `{"ok":true}`

### GET /api/auth/me
→ `{"username":"admin"}`

## 节点 Node
对象：
```json
{
  "id": 1,
  "name": "香港-1",
  "remark": "",
  "token": "<节点令牌，仅详情或创建返回>",
  "online": true,
  "last_seen": 1767000000,
  "agent_version": "agent 版本号",
  "core_version": "2.9.6",
  "upgrade": {"state":"idle","msg":"","target":"","updated_at":0},
  "upgrade_available": false,
  "ip": "agent 连入时的来源 IP",
  "sys": {"cpu": 3.5, "mem_used": 123456789, "mem_total": 8000000000, "uptime": 123456, "load1": 0.1, "core_procs": 3, "core_rss": 12000000},
  "core_mode": "per_rule",
  "unhealthy_targets": 0,
  "rule_count": 3,
  "traffic_up": 0,
  "traffic_down": 0,
  "created_at": 1767000000
}
```
- `sys` 来自 agent 心跳（离线时为最后一次值，可能为 null）。
- `traffic_up` = 该节点所有规则 `traffic_up` 之和，`traffic_down` 同理。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | /api/nodes | 列表（不含 token） |
| POST | /api/nodes | req `{"name","remark","core_mode?"}` → 完整 Node（含 token） |
| GET | /api/nodes/:id | 详情（含 token） |
| PUT | /api/nodes/:id | req `{"name","remark","core_mode?"}` |
| DELETE | /api/nodes/:id | 删除节点及其规则、流量记录；在线时先通知 agent 清空规则 |
| POST | /api/nodes/:id/reset-token | 重新生成 token（旧 agent 连接立刻断开） → Node |
| GET | /api/nodes/:id/install | → `{"install":"<一行安装命令>","uninstall":"<一行卸载命令>","arch":["amd64","arm64"]}`，已填好面板地址与 token（见“被控安装”） |

## 转发规则 Rule
对象：
```json
{
  "id": 1,
  "node_id": 1,
  "name": "游戏加速",
  "listen_port": 30001,
  "listen_addr": "0.0.0.0",
  "remote": "1.2.3.4:443",
  "extra_remotes": ["5.6.7.8:443"],
  "balance": "",
  "protocol": "tcp+udp",
  "listen_transport": "",
  "remote_transport": "",
  "enabled": true,
  "conn_log": true,
  "health_check": true,
  "failover": false,
  "targets_health": [],
  "status": "running",
  "status_msg": "",
  "traffic_up": 0,
  "traffic_down": 0,
  "created_at": 1767000000,
  "updated_at": 1767000000
}
```
字段说明：
- `remote` / `extra_remotes`：`host:port`，host 可以是 IPv4、`[IPv6]`、域名。
- `balance`：空串或 fwd-core 支持的 `"roundrobin: 1, 1"` / `"iphash: 2, 1"` 等格式，仅在有 `extra_remotes` 时生效。
- `protocol`：`tcp` | `udp` | `tcp+udp`。
- `conn_log`：是否记录来源 IP 的连接明细。创建时省略默认 `true`，可显式设为 `false`；编辑时省略保留原值。
- `listen_transport` / `remote_transport`：高级选项，原样写入 fwd-core 配置（如 `ws;host=example.com;path=/chat`、`tls;sni=example.com`），空则不写。
- `status`：`running` | `stopped` | `error` | `pending`（已下发未确认）。`status_msg` 为错误信息（如端口占用、fwd-core 退出日志最后一行）。
- `traffic_up`：客户端→节点（入站，nft input dport 计数）；`traffic_down`：节点→客户端（出站，nft output sport 计数）。
- 同一节点 `listen_port` 唯一（不同协议也不允许重复），范围 1-65535。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | /api/rules?node_id=1 | 列表，node_id 可选 |
| POST | /api/rules | 创建，body 为 Rule 的可写字段（name, node_id, listen_port, listen_addr, remote, extra_remotes, balance, protocol, listen_transport, remote_transport, enabled, conn_log） |
| PUT | /api/rules/:id | 修改（node_id 不可改） |
| DELETE | /api/rules/:id | 删除 |
| POST | /api/rules/:id/toggle | 启停切换 → Rule |
| POST | /api/rules/:id/reset-traffic | 清零该规则流量 → Rule |

写操作后面板立即把该节点的**完整规则集**推给 agent；agent 离线时规则 `status` 为 `pending`，上线后自动同步。

## 统计
### GET /api/stats/overview
→
```json
{"node_total":3,"node_online":2,"rule_total":10,"rule_running":8,
 "traffic_up":123,"traffic_down":456,"today_up":12,"today_down":34}
```
`today_*` 按服务器本地时区（环境变量 `TZ`，默认 Asia/Shanghai）自然日。

### GET /api/stats/traffic?range=24h|7d|30d&node_id=&rule_id=
→ `[{"t":1767000000,"up":123,"down":456}, ...]`
- `24h` 按小时 24 个点；`7d` 按小时 168 个点；`30d` 按天 30 个点。没有数据的时段补 0。`node_id` / `rule_id` 都不传为全局。

### GET /api/stats/top?range=24h|7d|30d&limit=10
→ `[{"rule_id":1,"rule_name":"...","node_name":"...","up":1,"down":2}]` 按 up+down 降序。

## 系统
### GET /api/system/info
→ `{"version":"0.1.0","core_version":"2.9.6","agent_version":"0.2.0","panel_url":"http://x.x.x.x:18888"}`
`panel_url` 是数据库中当前生效的面板地址，用于生成安装命令。`PANEL_URL` 只用于首次初始化，无 Host 回退。

---

# Panel <-> Agent 协议（WebSocket）
- agent 连接：`GET {PANEL_URL}/api/agent/ws`，请求头 `Authorization: Bearer <node token>`。token 错误返回 401。同一节点新连接会踢掉旧连接。
- 消息为 JSON 文本帧：`{"type":"...","data":{...}}`。
- 断线后 agent 指数退避重连（1s→最多 30s）。**断线期间 agent 保持现有 fwd-core 转发进程继续运行**（面板挂了不影响转发），流量增量在本地累积，重连后补报。

| type | 方向 | data |
|---|---|---|
| `hello` | A→P | `{"version","core_version","hostname","arch"}`，连上后第一帧（面板将 `version`、`core_version` 分别公布为节点的 `agent_version`、`core_version` 字段） |
| `sync` | P→A | `{"rules":[{"id","listen_addr","listen_port","remote","extra_remotes","balance","protocol","listen_transport","remote_transport"}]}` 仅含 **enabled** 的规则，是完整期望集合；agent 对比当前进程做增删改 |
| `status` | A→P | `{"rules":[{"id","status","msg"}]}` 每次 sync 处理完、以及某个 fwd-core 进程异常退出时发送 |
| `report` | A→P | `{"sys":{...同 Node.sys},"traffic":[{"id":1,"up":100,"down":200}]}` 每 10 秒一次，traffic 为**自上次确认以来的增量** |
| `ack` | P→A | `{"seq":n}` 对 report 的确认；report 带 `"seq":n`，agent 收到 ack 后才把这段增量从本地清掉，未 ack 的在下次一起报（防丢、防重） |

协议表补充（字段可选，兼容不发送这些字段的 v1 实现）：

| 消息 | 可选字段位置与语义 |
|---|---|
| `hello` | `data.upgrade_supported`：支持一键更新的 agent 发送 `true`；旧版被控需先执行一次安装命令更新服务与程序。 |
| `hello` | `data.stream_id`：agent 首次初始化状态目录时生成的随机字符串，随状态持久化；同一状态目录重连、重启均保持不变，状态重建时生成新的值。面板按节点和 `stream_id` 记录已确认序号；省略时使用该节点的旧版默认流。 |
| `sync` / `status` | 帧顶层 `revision`：面板为本连接的每份 `sync` 分配递增的正整数。agent 在同步结果与后续状态报告中回传对应的 `revision`；面板忽略已过期的非零版本。省略或为 0 时按旧版状态消息处理。 |

- `report` 的 `seq` 在帧顶层，`ack` 的 `seq` 在 `data`。同一流内重发相同 `seq` 时保留原载荷；等待 ACK 期间采集到的新流量放入后续批次，不追加到原序号。面板完成事务后确认；已确认的 `seq` 再到达时仅重新确认，不重复计入流量。

agent 本地状态目录 `/var/lib/fwd-agent`（v1.1 起；v1.0 容器版为 `/data`）：`rules/<id>.toml`、`state.json`（未确认的流量增量、当前规则集），重启 agent 后用 state.json 恢复规则（不等面板）。

## 流量统计实现要求（agent）
- `nft` 表 `table inet fwd_agent`，链 `input`（`type filter hook input priority -150; policy accept;`）与 `output`（`hook output priority -150`），**只计数，不写 drop/accept 动作**，不影响宿主机已有防火墙。
- 每条规则：`tcp dport <port> counter comment "r<id>-in"`、`udp dport ...`（按 protocol），output 链用 `sport`，comment `r<id>-out`。
- 读取：`nft -j list table inet fwd_agent` 解析 counter bytes，与上一次读数做差得到增量；规则集变化重建表前先读一次计数，避免丢失。
- agent 退出时删除该表；启动时如果残留先删再建。
- 面板端把增量累加进 `rules.traffic_up/down`，同时写 `traffic_hourly(rule_id, hour_ts, up, down)`（UPSERT 累加）。默认保留 hourly 90 天（可在日志保留设置中修改），定时清理。

---

# 被控安装（v1.1 修订：被控不再使用 docker）

- 被控是两个原生二进制，**被控侧所有可见命名都不含 `fwd-core`**：
  - `fwd-agent`：agent 程序（独立的 Go main 包，`CGO_ENABLED=0` 静态编译）
  - `fwd-core`：转发内核（即 fwd-core v2.9.6 官方 musl 静态二进制，改名存放）
  - systemd 服务 `fwd-agent.service`；程序 `/usr/local/bin/fwd-agent`、`/usr/local/bin/fwd-core`；配置 `/etc/fwd-agent/agent.env`（`PANEL_URL`、`NODE_TOKEN`，权限 600）；状态目录 `/var/lib/fwd-agent`（规则配置为 `rules/<id>.toml`）；nft 表 `inet fwd_agent`，规则注释 `r<id>-in/out`；日志走 journald，标识 `fwd-agent`。
  - agent 进程启动转发内核的子进程名为 `fwd-core`，命令行 `fwd-core -c /var/lib/fwd-agent/rules/<id>.toml`。
- 面板镜像内置 amd64/arm64 两种架构的 `fwd-agent` 与 `fwd-core`，由面板直接分发，不依赖任何镜像仓库：
  - `GET /agent/install.sh`：安装脚本（无需鉴权，脚本内不含任何 token）。
  - `GET /agent/download/{fwd-agent|fwd-core}?arch=amd64|arm64`：下载二进制（无需鉴权）；响应头 `X-Checksum-Sha256`。
  - `GET /agent/checksums.txt`：所有文件的 sha256。
- 安装命令形如：`curl -fsSL {PANEL_URL}/agent/install.sh | bash -s -- --panel {PANEL_URL} --token {TOKEN}`
  - 脚本：检查 root 与 systemd；识别架构（x86_64→amd64，aarch64→arm64，其它报错）；缺 `nft` 时用 apt/dnf/yum/apk 安装 nftables；下载两个二进制并校验 sha256；写 env 与 unit；`systemctl enable --now fwd-agent`；重复执行即升级/改 token（幂等）。
  - unit 设置 `LimitNOFILE=1048576`、`Restart=always`、`RestartSec=3`。
- 卸载命令：`curl -fsSL {PANEL_URL}/agent/install.sh | bash -s -- --uninstall`：停止并禁用服务、删除 nft 表、删除程序、配置与状态目录。

---

# 注册、恢复、备份、更新与安全

## 1. 首次注册（替代环境变量管理员）
- 面板启动时若库中没有管理员：生成一次性 **setup key**（32 位随机，base32 或 hex），以醒目格式打印到日志：`[Forward-Go] 首次注册密钥: XXXX（仅在完成注册前有效）`。每次启动未注册时重新生成并打印（旧的失效）。只存哈希。
- `GET /api/auth/status`（无需鉴权）→ `{"initialized":false}`。前端据此在 `/login` 和 `/register` 之间跳转。
- `POST /api/auth/register`（无需鉴权）req `{"setup_key","username","password"}` → `{"token","expires_at"}`。仅在未初始化时可用，否则 409。setup key 错误计入登录同一套失败限速（5 次/IP 锁 10 分钟）。注册成功后 key 立即作废。
- 用户名 3–32 位 `[A-Za-z0-9_.-]`；密码 ≥ 8 位，不能与用户名相同。
- 旧部署（库里已有管理员）升级后直接视为已初始化。

## 2. 找回密码（日志一次性重置码）
- `POST /api/auth/forgot`（无需鉴权，无请求体）→ 始终 `{"ok":true}`。面板生成 **重置码**（8 位数字 + 字母混合，排除易混字符），打印到日志：`[Forward-Go] 密码重置码: XXXX-XXXX（15 分钟内有效，仅可使用一次）`。有效期内不重复生成、不作废已有码。仅在码用完或到期后生成，且全局至少间隔 60 秒；每来源 10 分钟最多受理 3 次，超出时静默返回相同结果。只存哈希，同一码只记录一次。
- `POST /api/auth/reset`（无需鉴权）req `{"code","new_password"}` → `{"ok":true}`。码错误同样计入失败限速；单个码错误满 5 次后不可用，等原有效期届满后才能补发；成功后立即作废。
- 命令行兜底：`docker compose exec panel forward-go reset-password`，交互或 `--password` 参数直接重置（容器内执行即视为有服务器权限）。
- **改密码 / 重置密码后，之前签发的所有 JWT 立即失效**（claims 里带 `ver`，与库中 `token_version` 比对）。

## 3. 备份与恢复
- `POST /api/backup/export` req `{"password":"当前管理员密码","include_traffic":true|false}` → 下载 `application/json`，文件名 `forward-go-backup-YYYYMMDD-HHMMSS.json`。内容：
  ```json
  {"format":"forward-go-backup","version":1,"created_at":0,"panel_version":"x",
   "nodes":[{...含 token}],"rules":[...],"traffic_hourly":[...可选],"settings":{...}}
  ```
  不包含管理员密码哈希、JWT 密钥。需再次输入密码，因为备份含节点 token。
- `POST /api/backup/import`（multipart，字段 `file`，外加 `password`）→ 校验格式与版本、所有字段按创建接口同样规则校验，**整体事务替换**节点、规则（和流量，若备份含有）。规则中的 `conn_log` 按备份值恢复；旧备份缺少此字段时默认开启。导入后在线 agent 用旧 token 的会被断开，重新按新数据连接；成功返回 `{"nodes":n,"rules":m}`。文件上限 50MB。
- 设置页提供“导出备份”“导入恢复”（导入前二次确认，提示会覆盖现有数据）。

### 3.1 自动备份

所有接口均需管理员 JWT。配置与运行结果存于面板数据库，无需新增环境变量。默认启用，每天面板时区 `03:00` 运行，保留 7 份，包含流量。按小时间隔的模式以最近一次运行起始时间为基准。启动时，如果没有成功备份或最近成功已过去一个周期，约 1 分钟后补跑；每天模式按本地日历计算周期。关闭自动调度不影响「立即备份」。

- `GET /api/backup/auto` → `{"config":{...},"timezone":"Asia/Shanghai","running":false,"last_run":0,"last_success":0,"last_result":"never","last_error":"","files":[{"name":"forward-go-backup-20261129-030000.json.gz","size":1234,"created_at":1795882800}]}`。时间为 Unix 秒，`0` 表示从未执行；`last_result` 为 `never` / `success` / `error`，`size` 为压缩后字节数，文件按时间倒序。无法读取备份目录时额外返回 `storage_error`。
- `PUT /api/backup/auto` → 更新后的配置。请求体必须提供全部字段：`{"enabled":true,"frequency":"daily","interval_hours":24,"daily_time":"03:00","retention":7,"include_traffic":true}`。`frequency` 为 `daily` / `interval`，间隔仅允许 `6` / `12` / `24`，`daily_time` 为面板时区的 `HH:MM`，`retention` 为 1–30 的整数。非当前模式的时间字段会保留，切换模式后才生效。
- `POST /api/backup/auto/run` → HTTP 202 `{"running":true}`，后台完成后通过 GET 查询结果；已有任务执行时返回 409。手动和定时任务共用同一个执行槽。
- `POST /api/backup/auto/download`，请求体 `{"name":"forward-go-backup-20261129-030000.json.gz","password":"..."}`。必须再次校验管理员密码，和登录等接口共用失败限速。成功返回解压后的 JSON 附件（`Content-Disposition` 后缀 `.json`、`Cache-Control: no-store`），可直接导入；无效文件名返回 400，文件不存在返回 404。
- `DELETE /api/backup/auto/:name` → `{"ok":true}`。只接受 `forward-go-backup-YYYYMMDD-HHMMSS.json.gz` 形式的普通文件，不接受路径和链接。

文件在数据目录的 `backups/`，gzip 压缩，权限 0700/0600，成功后仅轮转符合命名规则的普通文件。手动和自动备份遵守现有 JSON 格式及导入上限（解压后 50 MiB）；若流量过多导致备份超限，可在设置中关闭包含流量。格式中的 `settings` 仍是保留的空对象；自动调度策略、管理员账号、审计日志与连接日志不随 JSON 备份迁移。

## 4. 一键更新被控
- 面板镜像内置的被控版本：`GET /api/system/info` 增加 `agent_version`。
- 节点对象增加 `agent_version`（原 `version` 字段改名）、`upgrade`：`{"state":"idle|pending|downloading|installing|done|failed","msg":"","target":"版本","updated_at":0}`、`upgrade_available`（在线且面板内置 `agent_version` 按 SemVer 严格高于节点版本）。版本号是唯一的更新依据；即使只改 `fwd-core`，也必须发布更高的 `agent_version`。相同版本（包括仅改构建元数据）不会下发，也会被被控拒绝。内核哈希只用于校验文件及决定是否需要重启转发进程。
- `POST /api/nodes/:id/upgrade` → Node；`POST /api/nodes/upgrade` req `{"ids":[...]}`（空数组 = 全部可升级在线节点）→ `{"queued":n}`。
- WS 新消息：
  - `upgrade` P→A `{"version","agent_sha256","core_sha256","arch_urls":{"amd64":{...},"arm64":{...}}}`：下载地址为面板 `/agent/download/...`（使用相对路径；agent 解析为其已安装 `PANEL_URL` 的同源地址。改面板设置不改变已装节点的地址，只要原地址仍可访问就不影响一键更新）。
  - `upgrade_status` A→P `{"state","msg"}`。
- agent 流程：下载到 `/var/lib/fwd-agent/update/` → 校验 sha256 → 新二进制执行 `--selftest`（打印版本并退出 0）→ 原子替换（rename，保留 `.bak`）→ 上报 `installing` → 退出，由 systemd `Restart=always` 拉起新版本 → 新版本连上后 hello 中版本一致，面板置 `done`。新版本启动 60 秒内若连续崩溃 3 次，systemd `ExecStartPre` 检测到 `.bak` 与失败标记则回滚（实现方式由开发决定，必须可测）。
- 只更新 agent 且 `fwd-core` 文件不变时，重启或回滚会接管运行中的转发进程和计数。`fwd-core` 文件哈希变化时，按规则逐个重启转发进程。

## 5. 安全基线（必须满足）
- JWT：HS256，claims 含 `sub`、`exp`、`ver`；`JWT_SECRET` 未设置则随机 32 字节持久化在库。
- 所有 token / key / 码比较使用常量时间比较。
- 登录、注册、重置、改密与备份密码确认共用限速：IPv4 按单地址，IPv6 按 `/64`；取 `RemoteAddr`；仅当直连来源为回环、容器默认网关或额外可信代理时，才从右向左解析 `X-Forwarded-For`，或在该头不存在时使用单个合法的 `X-Real-IP`。同来源第 5 次认证失败返回 429，并锁定 10 分钟。全局每滚动分钟达到 300 次失败后，后续失败返回 429，未锁定来源的正确凭据不受影响。
- 响应头：`Content-Security-Policy`（`default-src 'self'`，按前端实际需要放宽 style）、`X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`、`Referrer-Policy: no-referrer`。
- 请求体大小限制（JSON 1MB，备份导入 50MB），WS 单帧上限 1MB，读超时。
- 规则字段严格校验：`listen_addr` 必须是合法 IP；`remote`/`extra_remotes` 只允许 `host:port`（host 为 IP、`[IPv6]` 或合法域名）；`balance` 只允许 `roundrobin|iphash` + 数字权重；`listen_transport`/`remote_transport` 只允许 fwd-core transport 语法字符集（字母数字及 `;=/.,:_-`），禁止换行和引号，防止配置注入。单节点规则数上限 1000。
- agent 侧：只执行面板下发的结构化指令，不执行任意命令；下载只接受同源地址并校验 sha256；状态目录 0700，配置 0600。
- 数据目录与 SQLite 文件权限 0600/0700；日志不打印 token、密码、JWT（注册 key 和重置码是唯一例外，因为这是设计上的取回渠道）。
- 依赖：Go `govulncheck`、`npm audit --omit=dev` 在 CI 中执行，失败即阻断。

## 6. 日志（四类）
前端新增「日志」菜单，四个 Tab。所有日志接口需要登录。

### 6.1 操作审计日志
- 表 `audit_logs(id, ts, ip, username, action, target_type, target_id, detail, success)`，默认保留 90 天（可配置），定时清理。
- 记录：登录成功/失败、注册、忘记密码请求、重置密码、改密码、CLI 重置、节点增删改/重置 token、规则增删改/启停/清零、备份导出/导入、自动备份配置/运行（手动与定时）/下载/删除、面板设置和日志保留设置、被控更新（发起与结果）、日志清理。`detail` 为简短中文描述，**绝不包含密码、token、密钥、重置码**。
- `GET /api/logs/audit?page=1&size=50&action=&ip=&from=&to=` → `{"total":n,"items":[...]}`，按时间倒序。

### 6.2 面板系统日志
- 面板进程内环形缓冲保存最近 2000 条 slog 记录（时间、级别、消息、关键字段），同时照常输出到 stdout。
- 注册密钥与重置码在缓冲中**脱敏**为 `****`（只在 stdout/docker logs 中可见）。
- `GET /api/logs/system?level=info|warn|error&limit=500&q=关键字` → `[{"ts","level","msg","attrs":{}}]`。

### 6.3 节点运行日志
- agent 自身日志用进程内环形缓冲保存最近 500 条；每条规则的 fwd-core 输出写到被控状态目录下 `logs/<id>.log`，查询返回最近最多 200 行。内核未逐行标注时间时，`ts` 使用该日志文件的最后写入时间。
- WS：P→A `logs_request` `{"req_id","rule_id":0|id,"lines":200}`；A→P `logs_response` `{"req_id","lines":[{"ts","source":"agent|core","rule_id","text"}]}`。agent 只返回自己的缓冲或已知规则日志，不读任意文件。新版 hello 通过 `logs_supported: true` 声明支持；否则查询返回 409。每次响应最大 512 KiB。
- `GET /api/nodes/:id/logs?rule_id=&lines=200` → 同步等待最多 10 秒，节点离线返回 409 `节点离线`。

### 6.4 规则连接日志
- 规则字段 `conn_log`（bool，默认 `true`）可在规则表单中关闭。升级时已有规则统一开启一次，节点重连后收到新配置；之后手动关闭的规则不会因面板重启再次开启。开启后记录新连接：`{ts, rule_id, proto, src_ip, src_port}`。
- 被控异步读取内核 conntrack 新连接事件，不阻塞转发。每节点任意一秒最多采集 200 条，超过速率或队列上限的事件计入 `conns_dropped`。来源 IP 排行按连接次数统计，不统计按 IP 的流量。
- agent 随 `report` 批量上报 `conns:[...]` 与本批次 `conns_dropped`；节点对象的 `conns_dropped` 是经过去重后的累计值。面板写表 `conn_logs`，默认保留 7 天（可配置），每条规则最多保留最近 10 万条。
- `GET /api/logs/connections?node_id=&rule_id=&ip=&from=&to=&page=1&size=100` → `{"total","items":[{"ts","rule_id","rule_name","node_name","proto","src_ip","src_port"}]}`。
- 前端提供按来源 IP 聚合视图：`GET /api/logs/connections/top-ips?rule_id=&range=24h` → `[{"ip","count","last_seen"}]`。

### 6.5 清理
- `DELETE /api/logs/{audit|connections}?before=<ts>`：手动清理 `ts < before` 的记录，未传 `before` 时默认为当前秒（本身记一条审计）。

## 7. 签名分发

- `/agent/checksums.txt` 含 `# version=<版本>`，各行依次为 `sha256`、`架构/程序`、`base64 签名`。
- `GET /agent/download/fwd-agent?arch=amd64` 与 `fwd-core` 同理。加 `&sig=1` 获取分离签名：`版本 base64签名`。
- 签名使用 Ed25519，签名消息是 `Forward-Go distribution v1`、程序名、架构、版本、SHA-256 小写摘要，各字段用换行分隔，末尾有换行。
- `forward-go keygen` 生成签名密钥对；只把公钥放进项目。`fwd-agent verify <file> <sig>` 离线验签。首次安装需从可信 HTTPS 或其它独立可信渠道取得安装脚本及其公钥；不能用同一不可信连接取得脚本和公钥作为信任根。
- 新版 agent 只接受由正式密钥签名且版本更高的正式版更新；失败使用原有本地回滚。本地验收构建不是可下发的升级目标。

## 8. 目标健康检查
- 规则新增字段 `health_check`（bool，默认 true）、`failover`（bool，默认 false，仅在有 `extra_remotes` 时可开）。
- agent 每 30 秒对每条开启健康检查的规则的每个目标做 TCP connect 探测（超时 3 秒；只做 TCP，UDP 规则也探测同端口 TCP，结果仅供参考并在界面标注），同一目标在多条规则中只探测一次。
- `report` 增加 `health:[{"rule_id","target","ok":bool,"latency_ms":int,"err":"","ts"}]`（只上报变化或每 5 分钟一次全量）。
- 规则对象增加 `targets_health:[{"target","ok","latency_ms","checked_at","err"}]`；面板保存 5 分钟粒度的延迟历史 24 小时：`GET /api/rules/:id/health?range=24h` → `[{"t","target","latency_ms","ok_ratio"}]`。
- `failover=true` 时：某目标连续 3 次失败即从该规则生效配置中摘除，连续 2 次成功恢复；全部目标都失败时保持原配置不动。摘除/恢复会重启该规则的转发进程（合并模式下见第 9 节），并写审计日志和系统日志。
- 目标状态变化写入系统日志；节点概览显示“异常目标数”。

## 9. 合并运行模式（降低多规则内存占用）
- 节点新增字段 `core_mode`：`per_rule`（默认，每条规则一个转发进程）| `merged`（该节点所有规则在同一个转发进程内）。`PUT /api/nodes/:id` 可修改，切换时 agent 重建进程（会短暂中断，界面二次确认）。
- 合并模式下：
  - 生成一份包含所有启用规则 endpoints 的配置；任何规则变化都重启该进程（界面在合并模式节点上编辑规则时提示“会短暂中断该节点全部规则”）。
  - 启动前 agent 逐个检查监听端口可用性，被占用的规则不放入合并配置并标记 `error`（避免一条规则导致整个进程起不来）。
  - 无缝更新/接管同样适用于合并进程。
  - 规则内核日志无法按规则区分，节点日志中显示为 `source=core(merged)`。
  - 规则 `status` 由合并进程状态决定。
- 节点详情显示当前模式、转发进程数与总内存；规则数 > 100 且为 `per_rule` 时界面提示可切换合并模式。
- `report.sys` 增加 `core_procs`、`core_rss`（所有转发进程 RSS 之和）。

## 10. 版本信息

- `GET /api/system/info` → `{"version","agent_version","core_version","panel_url","latest_version?","update_available"}`。
- `GET /api/system/changelog?from=<版本>&to=<版本>` → `[{"version","date","sections":{"新功能":[...]}}]`。语义化版本范围左开右闭，两端可选。
- 面板默认每 6 小时检查公开正式版，只提醒、不自动安装。`CHECK_UPDATE=false` 可关闭初始默认值；保存后以数据库设置为准。

## 11. 系统设置

- `GET /api/settings/panel` → `{"panel_url":"https://panel.example.com","trusted_proxies":"","detected_proxies":["127.0.0.1","::1","172.31.0.1"]}`。`PUT` 同路径，提交 `panel_url`、`trusted_proxies`，成功返回同样的结构；保存立即生效。地址必须为 HTTP(S) 绝对 URL，不含账号、查询参数或片段，可包含反向代理子路径。
- `trusted_proxies` 是额外可信代理，逗号分隔的 IP/CIDR，可留空；`detected_proxies` 是只读列表，列出回环代表地址和当前默认网关。实际信任 `127.0.0.0/8`、`::1`、自动检测出的网关单个地址与额外代理，不自动信任其它私网地址。网关在启动时和每 5 分钟重新读取；IPv4 与 IPv6 路由表独立读取，失败的地址族不使用旧网关，另一地址族仍生效。IPv6 路由表不存在视为未启用 IPv6，不告警。回环和显式配置不受读取失败影响。节点 IP 在每次 WebSocket `hello` 时按当前规则计算。
- `GET /api/settings/retention` → `{"audit_log_days":90,"conn_log_days":7,"traffic_history_days":90}`。`PUT` 同路径，提交全部三个字段，成功返回当前值。范围依次为 7–3650、1–90、7–3650 天（每一天按 24 小时计）。查询立即按对应留存范围过滤，曲线仍保持既有时间桶、范围外无数据；下次维护清理超期记录。累计流量和目标健康历史不受此设置影响。
- 均需管理员登录，格式或字段不合法返回 `400 {"error":"中文错误"}`。成功的设置变更写审计（`settings.panel`、`settings.retention`、`backup.auto.update`），记录校验后的 `before` / `after` 值。
- 数据库缺少设置时才从 Compose 环境变量或默认值初始化。之后以数据库为准，包括显式保存的空额外可信代理列表。`LISTEN` 和 `DATA_DIR` 是进程启动参数，不由 API 管理。

## 12. 离线 IP 信息与来源地址

- 节点响应、审计日志条目（含登录）、连接明细及 `/api/logs/connections/top-ips` 条目可包含 `ip_geo: {"region":"美国","asn":15169,"as_name":"Google LLC"}`。各成员独立可省略，没有数据时省略 `ip_geo`。私有、保留地址显示「内网」，回环显示「本机」，不查询数据库。
- 规则响应可包含 `target_geo`，按原始目标字符串（`host:port`）索引 `ip_geo` 同结构的对象，涵盖主目标和备用目标。只查询 IP 字面量，不解析域名。归属地、ASN 不进入备份。
- 面板设置响应的只读 `cloudflare_proxy` 表示已内置 Cloudflare 网段。`clientIP` 仅当直连来源或从右往左走过的可信代理链到达 Cloudflare 网段时，才采用单个合法 `CF-Connecting-IP`；该头缺失或非法时继续向左解析 XFF。普通公网直连不能使用转发头。登录限速、审计和 WebSocket 握手都使用此规则，每次节点 `hello` 重新记录来源。
- 创建规则省略 `protocol` 时默认 `tcp`；更新不传时保留现有协议。导入的旧备份没有协议（或为空）时，保留旧表单的 `tcp+udp` 默认；显式协议原样验证与恢复。

- 节点对象保留 `ip`、`ip_geo`，新增 `ipv4`、`ipv6`（无地址时为空字符串），及可省略的 `ipv4_geo`、`ipv6_geo`（结构同 `ip_geo`）。支持探测的被控在 WebSocket 初次同步后及每小时强制用 `tcp4`、`tcp6` 请求面板：`GET /agent/whoami?family=4` / `?family=6`，通过 `Authorization: Bearer <节点令牌>` 鉴权，来源地址沿用可信代理与 Cloudflare 识别规则。来源与请求地址族一致时返回 `200 {"ip":"…"}` 并记录地址；不一致返回 `204`。随后 `POST /agent/whoami` 提交 `{"ipv4":true,"ipv6":false}` 一类结果（返回 `204`），清空本轮探测失败的地址族。旧被控仅按 WebSocket 来源填对应地址族。

## 13. 离线 IP 数据更新

以下接口均需管理员登录：

- `GET /api/settings/ipdata` 返回 `auto_update`、`interval_days`、`updating`、`last_check_at`（Unix 秒，未检查为 `0`）、`last_error` 和 `sources`。每个来源包含 `key`（`ip2region` / `dbip_asn`）、`name`、`license`、`url`、`version`、`updated_at`（Unix 秒）、`size`（字节）、`origin`（`image` / `downloaded`）。
- `PUT /api/settings/ipdata` 提交 `{"auto_update":true,"interval_days":30}`，周期只允许 `7` / `30`，返回同 GET。默认开关开启、周期 30 天。
- `POST /api/settings/ipdata/update` 手动触发，返回 `202 {"started":true}`；已在更新时返回 `409`。通过 GET 轮询 `updating` 和 `last_error`。设置修改、手动触发及结果写入审计。
- ip2region 用 `https://api.github.com/repos/lionsoul2014/ip2region/commits?path=data&per_page=1` 获取数据提交，再从 `https://raw.githubusercontent.com/lionsoul2014/ip2region/<提交>/data/` 下载两种地址族的 XDB。DB-IP 文件为 `https://download.db-ip.com/free/dbip-asn-lite-YYYY-MM.mmdb.gz`。支持标准 `HTTPS_PROXY`；不发送业务 IP。上游文件未签名，启用前检查大小、解压、格式和已知地址。每个来源独立原子切换，保留上一版本并清空查询缓存。启动时，只有较新且仍通过校验的下载版才优先于内置数据。

## 14. 面板在线升级

以下接口均需管理员登录：

- `GET /api/system/update` 返回 `current`、`latest`、`available`、`published_at`（Unix 秒）、`notes`（Markdown）、`release_url`、`checked_at`（Unix 秒）、`auto_check`、`state`（`idle` / `checking` / `downloading` / `verifying` / `ready` / `restarting` / `failed`）、`progress`（0–100）、`error`、`running_from`（`image` / `data`）。`GET /api/system/info` 的 `update_available` 供侧边栏使用。
- `POST /api/system/update/check` 立即检查固定仓库 `dingding229/Forward-Go` 的正式 Release，返回同 GET。`PUT /api/system/update` 提交 `{"auto_check":true}`，返回同 GET。
- `POST /api/system/update/apply` 提交 `{"version":"2.4.0"}`（不带 `v`），必须是已检查到的、更高的正式版；接受后返回 `202 {"started":true}`，已有操作时返回 `409`。轮询 GET 查看进度；`restarting` 时面板短暂不可用，可每 2 秒请求 `/api/system/info`，新版本上线后刷新；等待超过 120 秒时提示超时，并显示能取得的错误。检查、设置、升级及失败均写审计。

### 版本清单与签名

- GitHub Release 附件：`forward-go-release.json`、`forward-go-release.json.sig`、`forward-go-panel-linux-amd64.tar.gz`、`forward-go-panel-linux-arm64.tar.gz`。现有被控附件保持不变。
- 清单为 UTF-8 JSON：`format` 固定为 `1`；`version` 为不带 `v` 的正式版本；`assets` 按 `amd64` / `arm64` 索引。每项声明 `name`、`size`（压缩包字节数）、`sha256`（小写十六进制）和 `files`（相对路径到 `{ "size": …, "sha256": "…" }` 的映射）。
- `.sig` 为标准 Base64 编码的 Ed25519 签名，末尾可带换行；签名消息为 ASCII 前缀 `Forward-Go panel release manifest v1\n`（末尾为实际 LF）拼接清单的原始字节，包括清单末尾的换行。不需重排或重新序列化 JSON。验签信任镜像中编译进去的正式公钥，不信任数据目录提供的公钥。
- 包内仅允许清单列出的普通文件：`forward-go`（嵌入前端）、`CHANGELOG.md`、`THIRD_PARTY_NOTICES.md`、`licenses/ip2region.txt`、`agent/checksums.txt`、`agent/signing.pub`，以及 `agent/{amd64,arm64}/` 下的 `fwd-agent`、`fwd-core` 与各自 `.sig`。升级包不包含 IP 数据；查询继续使用已校验的下载版或当前镜像的内置数据。
- 解包拒绝路径穿越、链接和重复项；自检通过并完成 SQLite 快照后，才写入待启用版本。镜像程序一直管理启动和回退：每次校验签名与落盘文件哈希，仅从验过的密封快照启动 Linux 子进程；新版本确认启动后仍监控连续早退。失败时回退程序，不自动覆盖 SQLite；迁移不兼容时按 README 恢复升级前快照。
