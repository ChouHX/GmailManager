# Gmail Manager

多服务商邮箱账号管理与取件控制台，支持 **Gmail / Outlook / GMX / mail.com / WEB.DE**。**React + shadcn/ui + KokonutUI + Tailwind CSS v4 + Go + SQLite**，前后端打包在同一个容器内，静态资源直接嵌入 Go 二进制。

```
┌───────────────────────────────────────────────┐
│ 单一容器                                       │
│  Go (net/http)                                │
│   ├── /api/*   JSON API + 会话 Cookie          │
│   └── /*       embed 的 React SPA              │
│  SQLite  /data/gmailmanager.db                │
│  密钥    /data/secret.key（或 GM_SECRET）      │
└───────────────────────────────────────────────┘
```

## 前端栈

- **shadcn/ui**：Button / Input / Dialog / Select / Table / Tabs / Checkbox / Switch / Badge / Tooltip 等基础组件，源码在 `web/src/components/ui`，可自由修改
- **KokonutUI**（[kokonutui.com](https://kokonutui.com)）：`profile-dropdown`（顶栏账号菜单，含主题切换与按住退出）、`status-island`（批量取件进度浮岛）、`split-flap-text`（登录页翻牌副标题）、`loader`（加载态）
- **Tailwind CSS v4** + CSS 变量主题：`web/src/index.css` 定义 `:root` / `.dark` 两套 token，全站支持深色模式
- 无侧边栏：三个导航项直接放在顶栏，节省横向空间
- Dialog 遮罩只用半透明纯色，**不使用 `backdrop-filter`**，避免无 GPU 加速的机器出现卡顿

## 功能

### 1. 账号管理（按服务商分标签的表格）
- **Gmail / Outlook / GMX / mail.com / WEB.DE 五个标签页**，每个标签是独立号池，标签上显示账号数量；搜索、分页、批量操作、清空号池都只作用于当前标签
- 导入格式：
  - Gmail：`邮箱----密码----2FA密钥----应用专用密码`
  - Outlook 支持两种取件方式：
    - **IMAP**：`outlook.office365.com`，用账号密码 / 应用密码
    - **OAuth（推荐，号池常用格式）**：`邮箱----密码----ClientID----RefreshToken` —— 用 refresh token 换取 IMAP 访问令牌并走 **IMAP XOAUTH2** 登录（`outlook.office365.com`），访问令牌按有效期缓存，Microsoft 轮换后的新 refresh token 自动写回数据库；对连接抖动/限流（"User is authenticated but not connected" 等）自动重试
    - **Microsoft Graph**：填静态 Graph 访问令牌则改走 Graph v1.0 取件（`/me/mailFolders/{inbox|junkemail|deleteditems}/messages`）
    - 取件覆盖 收件箱 / 垃圾邮件（Junk）/ 已删除（Deleted）；两列 `邮箱----密码` 仍可走 IMAP 账号密码登录
  - GMX / mail.com / WEB.DE：`账号----密码`
  - 也支持「自动识别服务商」开关：按邮箱域名把每行归入对应标签（gmx.com/.us/.de… → GMX，@mail.com → Mail.com，@web.de → WEB.DE，其余 → Gmail）
  - 兼容 `----`、Tab、`|`、`,` 分隔；忽略空行与 `#` 注释行
  - 导入支持「覆盖已存在账号」，逐行返回新增 / 更新 / 跳过 / 失败明细
  - 导入时可填 **统一备注**，整批账号写入同一条备注（便于标记批次 / 客户）
- 每个账号可单独指定 IMAP 服务器与端口（留空则用服务商默认地址）
- Outlook 账号可在编辑对话框填写 Client ID / Refresh Token / Graph 访问令牌（三者均 AES-256-GCM 加密存储，列表脱敏，接口不回传明文）；留空时按 IMAP 账号密码取件
- Gmail 用应用专用密码登录 IMAP，GMX / mail.com / WEB.DE 用账号密码登录；取件密码列按服务商显示对应的那一列
- 增删改查、按邮箱或备注搜索、分页（每页可选 10 / 20 / 50 / 100 条，选择会记住）、批量选择与批量删除
- **批量备注**：勾选账号后统一写备注，或直接给当前服务商标签下全部账号打备注；留空即清空备注（上限 500 字）
- 导出全部或仅导出选中项
- 内置 TOTP（RFC 6238）实时计算 2FA 验证码，30 秒自动刷新
- 一键「验证 IMAP 登录」，直接确认该服务商的凭据是否可用（Gmail 验证应用专用密码，其余验证账号密码）
- **取件链接**：每个账号可生成免登录查看最新 10 封邮件的链接，不暴露账号密码/2FA/应用密码；支持批量生成并导出文本（未选账号时直接导出全部）
- **清空号池**：一键删除全部账号（需输入「清空」二次确认），同时清理取件链接与轮询任务
- 记录每个账号的最近取件时间、状态、最新邮件主题

### 2. 账号取件（表格）
- 顶部 **批量取件** 按钮：多线程（前端 5 并发 + 服务端并发上限）获取当前页每个账号的最新 1 封邮件
- 勾选账号后，批量取件只作用于所选账号
- 每行最后一列 **取件** 按钮：获取该账号最新 10 封邮件，在 Dialog 中展示列表
- 点击列表中的邮件 → 查看正文详情（HTML 安全净化渲染 / 纯文本切换 / 附件列表 / 复制全文）
- 取件范围默认 **收件箱 + 垃圾箱（含已删除）**，可在页面顶部切换为仅收件箱 / 仅垃圾箱 / 仅已删除（各服务商文件夹名不同，后台自动识别）
- 邮件列表直接标出 6 位验证码，点击即可复制；正文页顶部同样展示候选验证码
- 批量取件时底部 KokonutUI **StatusIsland** 实时显示每个账号的结果，悬停/点击可展开完整列表
- 失败原因直接显示在表格里，悬停可看完整错误

### 3. 批量改密（GMX / mail.com）
- 顶部导航 **批量改密** 独立页面：选择 GMX / Mail.com 标签、勾选要改的账号（支持全选，未勾选时改当前标签全部账号）
- 走服务商网页账号中心（1&1 Mail & Media CISS）：登录 → 改密页 → 提交 → 用新密码在全新会话里回验
  - 新密码 = 原密码 + 后缀（默认 `!Aa9`，不足 8 位补 `9`）
  - 可设并发数（1-8）、请求间隔（默认 5 秒）、单请求超时（默认 40 秒）、失败重试次数（默认 2）
  - 可选代理列表（每行一个）：`host:port`、`user:pass@host:port`、`host:port:user:pass`、`socks5://…`；留空直连
  - **动态住宅代理自动轮换**：代理里含 `sid-xxx`（如 `socks5://-region-HK-sid-MWqZCv4V-t-5:@hk-premium.1024proxy.io:3000`）时，每个账号 / 每次重试都会换一个新的 sid，同一条代理即可换出口 IP；不含 `sid-` 的按账号顺序轮询
- 后台任务 + 进度轮询：任务在服务端 goroutine 中执行，**支持后台运行**；切走标签页 / 刷新浏览器再回来会自动恢复当前（或 30 分钟内最近一次）任务的进度（`GET /api/password-change` 列出任务），页面右侧实时显示 每个账号 排队中 / 改密中 / 成功 / 待确认 / 失败 与原因，可中途取消
- 改密成功（含「改密成功但回验失败」的待确认）后，数据库中的账号密码自动更新为新密码，后续取件无需手工改
- 原密码错误等确定性失败不重试；风控 / 超时等瞬时失败按重试次数退避重试
- 接口：`POST /api/password-change`（启动，返回 jobId）、`GET /api/password-change/{id}`（进度）、`POST /api/password-change/{id}/cancel`（取消）

### 4. 定时轮询 + Discord 通知
- 顶部导航 **定时轮询**：创建后台轮询任务，**轮询范围默认是号池全部账号**，也可按**账号分类**（Gmail / Outlook / GMX / Mail.com / WEB.DE）或指定单个邮箱；按设定的间隔（最小 30 秒，最大 24 小时）自动检查范围内每个账号最近 **5 封**邮件
- 单账号优先于分类：指定邮箱时忽略分类；分类下没有账号、号池为空时任务会明确报错而不是静默成功
- 批量模式（全部账号 / 分类）下逐个账号轮询，缺少凭据或登录失败的账号会跳过并在结果中列出，命中邮件统一合并成一条 Discord 通知
- 匹配条件可选：**邮件标题** 与 **发件人**，两者同时填写时为「且」关系；都不填不允许保存
- 匹配语法：纯文本 = 包含匹配（忽略大小写）、`*` = 通配、`re:正则` = 正则、`case:` 前缀 = 区分大小写
  - 例：`*验证码*`、`@bank.com`、`re:^INVOICE-\d+$`、`case:OTP`
- 命中后通过 **Discord webhook** 推送（一条消息内最多 10 条 embed，超出自动分批），含账号、标题、发件人、时间、位置与摘要
- 任务支持启用 / 停用、**立即轮询一次**（不受间隔限制）、编辑、删除；停用或删除账号时关联任务一并清理
- 表格实时展示上次轮询时间、命中次数、错误原因；页面每 15 秒自动刷新，轮询器每 5 秒检查一次到期任务
- Webhook 链接可在 Dialog 内一键 **测试**，确认频道配置正确

## 快速开始（Docker）

镜像由 GitHub Actions 在每次推送到 `main` 时构建，并推送到 GitHub Container Registry。本地**只需拉取，无需构建**：

```bash
# 1. 拉取最新镜像并启动
docker compose pull
docker compose up -d

# 2. 打开 http://localhost:8080
#    默认账号 admin / admin123 —— 请务必修改！
```

镜像地址：`ghcr.io/chouhx/gmailmanager:latest`

### 镜像标签

| 触发方式 | 标签 |
| --- | --- |
| 推送到 `main` | `latest`、`main`、`sha-<短哈希>` |
| 推送 `v1.2.3` 标签 | `1.2.3`、`1.2`、`latest` |
| Pull Request | 仅构建验证，不推送 |

> GHCR 上的包默认是私有的。首次使用前，到 GitHub → 你的头像 → Packages → `gmailmanager` → Package settings，把可见性改为 Public；或先 `docker login ghcr.io -u <用户名>` 再拉取。

### 从源码构建（可选）

不想用 CI 产物时，用覆盖文件从本地源码构建：

```bash
docker compose -f docker-compose.yml -f docker-compose.build.yml up -d --build
```

国内网络较慢时，修改 `docker-compose.build.yml` 里的 `build.args`：

```yaml
args:
  NPM_REGISTRY: https://registry.npmmirror.com
  GOPROXY: https://goproxy.cn,direct
```

生产部署请至少设置：

```yaml
environment:
  GM_ADMIN_USER: admin
  GM_ADMIN_PASSWORD: "换成强密码"
  GM_SECRET: "换成一串足够长的随机字符串"   # 不设置则自动生成到 /data/secret.key
```

> 修改 `GM_SECRET` 后，之前用旧密钥加密的数据将无法解密，请勿随意变更；若不设置，密钥随 `/data` 卷一起持久化。

### 版本信息

`GET /api/health` 会返回构建版本与提交号，便于确认线上跑的是哪个镜像：

```bash
curl -s localhost:8080/api/health
# {"status":"ok","time":...,"version":"main","commit":"a2f95fb..."}
```

### 数据持久化

数据库与密钥都在 `/data`（compose 中映射为命名卷 `gmailmanager-data`）。
备份时同时保留 `gmailmanager.db` 与 `secret.key`（或记住 `GM_SECRET`），否则密文无法还原。

## 本地开发

```bash
# 后端（默认 :8080，数据写入 ./data）
go run .

# 前端（:5173，/api 代理到 :8080）
cd web && npm install && npm run dev
```

构建生产前端后，`go build` 会把 `web/dist` 嵌入二进制：

```bash
cd web && npm run build && cd .. && go build -o gmailmanager .
```

## 环境变量

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `GM_ADMIN_USER` | `admin` | 管理员用户名 |
| `GM_ADMIN_PASSWORD` | `admin123` | 管理员密码 |
| `GM_SECRET` | 自动生成 | 凭据加密密钥（AES-256-GCM） |
| `GM_DATA_DIR` | `/data` | 数据目录 |
| `GM_DB_PATH` | `/data/gmailmanager.db` | SQLite 路径 |
| `GM_ADDR` | `:8080` | 监听地址 |
| `GM_IMAP_HOST` | `imap.gmail.com` | 默认 IMAP 服务器（填默认值以外的地址会全局覆盖各服务商地址，配合中转/自建网关使用） |
| `GM_IMAP_PORT` | `993` | IMAP TLS 端口 |
| `GM_IMAP_PROXY` | 空 | IMAP/Graph 走代理，如 `socks5://127.0.0.1:10808`；GMX/mail.com 在国内常需代理 |
| `GM_GRAPH_BASE_URL` | 空（默认 graph.microsoft.com/v1.0） | Microsoft Graph 端点，一般无需设置 |
| `GM_GRAPH_TOKEN_URL` | 空（默认 login.microsoftonline.com） | Microsoft 身份令牌端点，带路径时按原样使用 |
| `GM_GRAPH_TENANT` | `consumers` | Microsoft 身份租户；个人 outlook.com / hotmail.com 账号用 `consumers`（不要用 organizations） |
| `GM_FETCH_CONCURRENCY` | `6` | 服务端并发取件上限 |
| `GM_FETCH_TIMEOUT_SECONDS` | `60` | 单账号取件超时 |
| `GM_FETCH_LIMIT` | `10` | 单账号默认取件数量 |
| `GM_IMAP_PLAINTEXT` | `false` | 仅测试用：关闭 IMAP TLS（Gmail 必须为 false） |
| `GM_SESSION_HOURS` | `12` | 会话有效期 |
| `GM_COOKIE_SECURE` | `false` | 启用 HTTPS 后设为 `true` |

## 技术要点

- **多服务商**：`internal/provider` 集中定义各服务商的 IMAP 地址、登录凭据与文件夹名；GMX 按域名在 `imap.gmx.net`（.de/.net/.at）与 `imap.gmx.com`（.com/.us）之间自动选择并可回退；Outlook 使用 `outlook.office365.com`，垃圾箱/已删除对应 `Junk Email` / `Deleted Items`。
- **Outlook OAuth 令牌缓存**：access token 按「Client ID + 邮箱」缓存（不按 refresh token——Microsoft 每次换取都会轮换 refresh token 并作废旧值，按它做 key 会导致每个请求都刷新、并发请求必有一个 `AADSTS70000 invalid_grant`）；同账号刷新加互斥锁（并发只换一次），并记住最新 refresh token、剔除复制带入的空白字符，轮换后写回数据库。
- **Outlook 取件**：`internal/imapx/xoauth2.go` 实现 IMAP XOAUTH2（`user=…\x01auth=Bearer …\x01\x01`）；`internal/imapx/graph.go` 实现 OAuth2 刷新令牌流程（`/{tenant}/oauth2/v2.0/token`（默认 `consumers` 租户），`grant_type=refresh_token`，显式作用域 `https://outlook.office.com/IMAP.AccessAsUser.All offline_access`（失败再试 `outlook.office365.com`；不使用 `.default`，个人账号会报 AADSTS90023），访问令牌按有效期缓存，轮换后的 refresh token 通过回调写回数据库）以及 Graph v1.0 取件（`/me/mailFolders/{inbox|junkemail|deleteditems}/messages`、`/me/messages/{id}` 正文与附件、`/me` 校验）。有 Client ID + Refresh Token 时走 IMAP XOAUTH2，只有静态 Graph 令牌时走 Graph，否则用账号密码登录 IMAP；对超时/断连/Outlook 限流等瞬时错误自动重试（最多 4 次，退避 1/2/3 秒）。
- **取件**：`github.com/emersion/go-imap` 直连各服务商 IMAP（TLS），登录后优先用 `\Junk` / `\Trash` 特殊用途标记定位垃圾箱与已删除目录，没有标记时按各服务商的文件夹名（Spam / Spamverdacht / Trash / Gelöscht / Papierkorb…）匹配，三个目录合并后按时间倒序截取。
- **验证码提取**：列表与正文都会扫描 6 位数字，带「验证码 / code / verification / OTP」等关键词附近的优先，过滤 000000 这类重复数字，前端可一键复制。
- **IMAP 代理**：`GM_IMAP_PROXY` 支持 SOCKS5 / HTTP 代理（`golang.org/x/net/proxy`），适合 GMX / mail.com 需要代理的网络环境。
- **邮件正文**：`go-message` 解析 MIME（自动处理非 UTF-8 字符集），HTML 经 `bluemonday` 白名单净化后才交给前端渲染，移除脚本与事件属性。
- **凭据安全**：密码、2FA 密钥、应用专用密码均以 AES-256-GCM 加密入库；列表接口只返回掩码，绝不回传明文。
- **会话**：HMAC-SHA256 签名的 HttpOnly Cookie，登录失败 5 次锁定 5 分钟。
- **并发**：单账号取件受全局信号量限制，避免触发 Gmail 的并发连接限制。

## 目录结构

```
main.go                     入口、静态资源嵌入与 SPA 回退
internal/config             环境变量配置
internal/store              SQLite 数据访问、导入导出格式
internal/secret             AES-256-GCM 加密
internal/totp               TOTP 计算
internal/gmxpass            GMX / mail.com 网页账号中心改密客户端与批量流程
internal/imapx              IMAP / Microsoft Graph 取件与 MIME 解析
internal/mailauth           各服务商凭据解析（应用密码 / 账号密码 / OAuth 刷新令牌 / Graph 令牌）
internal/matcher            标题 / 发件人匹配（包含、通配、正则）
internal/notify             Discord webhook 推送
internal/watcher            定时轮询调度器
internal/api                HTTP API、会话、中间件
web/                        React + shadcn/ui + KokonutUI 前端（Vite）
Dockerfile                  三阶段构建（前端 → Go → alpine 运行时）
docker-compose.yml          一键部署
```

## 测试

```bash
go test ./...
```

覆盖：匹配规则（包含 / 通配 / 正则 / 大小写）、Discord 推送（embed 组装、分批、错误码）、轮询任务（命中推送、无命中不推送、webhook 失败、停用与缺应用密码、调度器自动触发、账号删除级联清理）、导入导出格式解析、账号 CRUD 与分页、加密往返与错误密钥、TOTP 标准测试向量、IMAP 取件（内置内存 IMAP 服务器，验证收件箱/垃圾箱/已删除合并、数量限制、错误密码、邮件详情与 HTML 净化）、HTTP API 全流程（登录鉴权、CRUD、导入、批量取件参数校验、SPA 回退）。
