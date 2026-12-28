# MailDesk

**简体中文** | [English](./README_EN.md)

本地部署的多账号邮件收发、模板管理、队列群发与本地 REST API 工作台，基于 **Go + Vue 3 + SQLite** 构建，单文件可执行程序，开箱即用。

---

## 核心功能

### 1. 多协议邮箱管理与大池并发
- **微软 OAuth 2.0**：支持 Microsoft Graph 与 Outlook REST，支持 Refresh Token 四列批量导入、后台静默续期与访问令牌缓存。
- **常见国内与国际邮箱**：原生支持 QQ、163、126、Foxmail、Gmail 及自定义 SMTP/IMAP 授权码批量导入与在线校验。
- **批量复检与授权恢复**：支持 10/20/32 并发静默复检本机 Refresh Token，区分临时发信受限（HTTP 403）与真实授权失效（HTTP 401 / `invalid_grant`），避免临时限额误锁账号。

### 2. 发送任务与慢速防拦截调度
- **大发件池并发容错**：支持 `1–100` 并发（单发件箱同一时刻仅发一封）；单邮箱出现未授权、限流或连续拒信时自动剔除本轮发件池，其余健康邮箱继续发送，绝不自动重发已尝试/待核对的收件人。
- **全局随机发送间隔**：支持一键预设（默认 `4–8 秒 / 约 10 封/分钟`）或 `0–60 秒` 自定义随机间隔，跨并发全局错峰调度，暂停/取消毫秒级中断等待。
- **随机模板池与检测邮箱**：支持单模板或从模板库随机抽取；支持输入检测邮箱并在创建任务时随机插入发送列表，便于实时核验投递落点。

### 3. 邮件模板与内容库
- **双栏实时预览编辑**：内置多套响应式 HTML 邮件模板（通知、验证码、重置密码、欢迎引导、活动权益、安全提醒、老客户回访等），左侧编辑文案与参数，右侧实时同步预览并支持缩放。
- **动态参数与内容库**：支持收件人邮箱、6 位随机验证码、自然问候/主题词/结语与「内容库」分类文案随机抽取，创建任务时为每位收件人独立冻结内容，降低相似度。

### 4. 多账号收信箱与本地 REST API
- **高并发统一收信**：自动适配 Outlook REST、Microsoft Graph 与 IMAP TLS，支持单号实时刷新及 `1–64` 并发全量同步，内置验证码自动提取与一键复制，支持分主机智能限流。
- **本地 REST API**：默认监听本机回环 `http://127.0.0.1:23180/v1/*`，支持免密本机调用或按需开启 API Key 鉴权，方便外部脚本与 AI 工作流集成。

### 5. 客户管理与分组采集
- 支持多格式客户名单导入与去重、邮箱服务商筛选、自定义分组、按历史提交记录过滤未发客户，以及对接本地 OneBot V11 协议拉取群成员并记录拉取状态。

---

## 快速开始

仓库已包含预编译的前端静态资源（`app/site/`），**无需安装 Node.js 即可直接编译运行**：

```bash
# 1. 克隆仓库
git clone https://github.com/Leye-l/MailDesk.git
cd MailDesk

# 2. 运行 Go 单元测试
go test ./app

# 3. 编译可执行程序（Windows）
go build -o MailDesk.exe ./app

# 4. 启动服务（固定访问地址 http://127.0.0.1:23180/）
./MailDesk.exe
```

### 前端二次开发

如需修改 `web/` 下的 Vue 3 界面，需安装 Node.js 18+：

```bash
cd web
npm install
npm test
npm run check:ui
npm run build
cd ..
go build -o MailDesk.exe ./app
```

---

## 本地 REST API 概览

服务启动后默认提供以下本机接口（基础路径 `http://127.0.0.1:23180/v1`）：

| 方法 | 路径 | 说明 |
| :--- | :--- | :--- |
| `GET` | `/v1/health` | 服务状态、版本号、已连接账号数与缓存邮件数 |
| `GET` | `/v1/accounts` | 分页查询邮箱账号及最近收信同步状态（不含密钥） |
| `POST` | `/v1/inbox/sync` | 同步单个账号或高并发批量同步全部账号收件箱 |
| `GET` | `/v1/inbox/sync/status` | 查询批量同步进度、成功/失败计数与错误明细 |
| `POST` | `/v1/inbox/sync/cancel` | 停止进行中的收信箱批量同步任务 |
| `GET` | `/v1/inbox/messages` | 搜索/分页读取已同步邮件 |
| `GET` | `/v1/inbox/message` | 读取单封邮件完整正文并自动提取验证码 |
| `GET` | `/v1/inbox/latest` | 一站式查询最新邮件并提取验证码（`refresh=1` 时实时刷新） |
| `POST` | `/v1/send` | 使用指定已连接账号发送纯文本或 HTML 邮件 |
| `GET` | `/v1/customers` | 分页查询客户名单 |
| `GET` | `/v1/templates` | 分页查询已保存模板 |
| `GET / POST` | `/v1/tasks` | 查询任务列表或创建发送任务 |
| `POST` | `/v1/tasks/{id}/start\|pause\|resume\|cancel` | 启动、暂停、继续或取消指定发送任务 |

---

## 目录结构

```text
MailDesk/
├── app/                 # Go 后端服务、SQLite 存储、OAuth/SMTP/IMAP 与任务调度
│   ├── email_templates/ # 内置 HTML 邮件模板源文件
│   └── site/            # 嵌入到二进制中的前端构建产物
├── web/                 # Vue 3 + Vite 前端源码与单元测试
├── tools/               # 构建、样式校验与打包辅助脚本
├── go.mod / go.sum      # Go 模块依赖
└── LICENSE              # MIT 开源协议
```

---

## 安全与隐私设计

- **仅监听本机回环**：Web UI 与本地 API 仅绑定 `127.0.0.1:23180`，自动拒绝跨站来源请求。
- **凭据加密落盘**：所有 OAuth 令牌、SMTP 授权码、任务正文与缓存邮件在 Windows 下通过原生 **DPAPI** 加密存储在本地 SQLite 中。
- **发信严格不自动重发**：每封邮件投递前先原子落盘队列与日志，网络不确定或失败条目绝不静默重试，避免重复发送。
- **合规使用**：请仅向已获授权或合规收集的收件人发送邮件，并遵守各邮件服务商的使用条款与反垃圾规范。

---

## 开源协议

本项目基于 [MIT License](./LICENSE) 开源；第三方依赖许可说明见 [THIRD_PARTY.txt](./THIRD_PARTY.txt) 与 [LICENSE-MSAL.txt](./LICENSE-MSAL.txt)。

---

## 赞助商

感谢以下赞助商为本项目的开发、测试与日常维护提供 **AI 模型 Token 与 API 额度赞助支持**：

<table>
  <tr>
    <td align="center" width="96">
      <a href="https://api.wanshwu.cn/" target="_blank" rel="noopener noreferrer">
        <img src="./docs/sponsor-wanshwu.jpg" width="68" height="68" alt="万事屋AI" />
      </a>
    </td>
    <td>
      <strong><a href="https://api.wanshwu.cn/" target="_blank" rel="noopener noreferrer">万事屋AI · AI API Gateway</a></strong><br />
      为本项目提供 <strong>AI Token 与 API 额度赞助</strong>。多模型统一 AI API 网关，兼容 OpenAI、Anthropic 与 Gemini 协议，支持高速流式输出、模型广场比价与开发者文档一站式接入。<br />
      访问地址：<a href="https://api.wanshwu.cn/" target="_blank" rel="noopener noreferrer">https://api.wanshwu.cn/</a><br />
      赞助商交流群：<a href="https://t.me/wanshwu_ai" target="_blank" rel="noopener noreferrer">https://t.me/wanshwu_ai</a>
    </td>
  </tr>
</table>
