# MailDesk

[简体中文](./README.md) | **English**

A self-hosted, local-first workbench for multi-account email management, responsive HTML template authoring, paced queue delivery, unified inbox synchronization, and local REST API automation — built with **Go + Vue 3 + SQLite** as a single standalone executable.

---

## Key Features

### 1. Multi-Protocol Mailbox Pool & High Concurrency
- **Microsoft OAuth 2.0**: Supports both Microsoft Graph and Outlook REST with batch Refresh Token import, silent background token renewal, and in-memory credential caching.
- **SMTP / IMAP Providers**: Built-in support for QQ, 163, 126, Foxmail, Gmail, and custom SMTP/IMAP authorization codes with concurrent import and live verification.
- **Batch Auth Recovery**: Concurrent silent re-validation (10 / 20 / 32 workers) using locally stored Refresh Tokens. Distinguishes temporary send-quota restrictions (`HTTP 403`) from revoked credentials (`HTTP 401` / `invalid_grant`) so temporary limits never permanently lock healthy accounts.

### 2. Paced Queue Delivery & Fault-Tolerant Sending
- **Large-Pool Fault Tolerance**: Configurable `1–100` worker concurrency (strictly one active submission per mailbox at a time). Unauthorized, rate-limited, or repeatedly rejected senders are automatically retired from the current run while healthy accounts continue uninterrupted. Attempted or uncertain recipients are never auto-retried.
- **Global Randomized Pacing**: One-click presets (default `4–8s` random delay, ~10 emails/min) or custom `0–60s` intervals enforced globally across all workers to eliminate bursts, with millisecond-level pause/cancel responsiveness.
- **Random Template Pool & Probe Email**: Send with a single template or draw randomly from a selected template pool per recipient, and optionally inject a probe email at a random queue position to verify live deliverability.

### 3. Template Workbench & Marketing Copy Library
- **Side-by-Side Live Preview**: Ships with responsive HTML templates (notices, verification codes, password resets, onboarding, promotions, security alerts, customer follow-ups) with instant split-pane live preview and zoom controls.
- **Per-Recipient Dynamic Parameters & Copy Library**: Supports recipient placeholders, per-recipient random 6-digit codes, natural randomized greetings/subjects/closings, and category-based random draws from the built-in Copy Library — frozen atomically per recipient at task creation time.

### 4. Unified Multi-Account Inbox & Local REST API
- **High-Concurrency Inbox Sync**: Automatically adapts across Outlook REST, Microsoft Graph, and IMAP TLS with single-account refresh, `1–64` concurrent full-pool sync, per-host concurrency throttling, and automatic verification code extraction.
- **Local REST API**: Listens on loopback `http://127.0.0.1:23180/v1/*` with zero-auth local access or optional API Key authentication for external scripts and AI workflows.

### 5. Customer & Group Management
- Multi-format contact import and deduplication, provider filtering, custom grouping, sent-history filtering, and optional local OneBot V11 group member import with fetched-group tracking.

---

## Quick Start

Pre-built frontend assets (`app/site/`) are included in this repository, so **Node.js is not required** to build and run MailDesk:

```bash
# 1. Clone the repository
git clone https://github.com/Leye-l/MailDesk.git
cd MailDesk

# 2. Run Go unit tests
go test ./app

# 3. Build the executable (Windows)
go build -o MailDesk.exe ./app

# 4. Launch MailDesk (fixed local address: http://127.0.0.1:23180/)
./MailDesk.exe
```

### Frontend Development

If you want to customize the Vue 3 UI under `web/`, Node.js 18+ is required:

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

## Local REST API Overview

Base URL: `http://127.0.0.1:23180/v1`

| Method | Endpoint | Description |
| :--- | :--- | :--- |
| `GET` | `/v1/health` | Service health, version, connected mailbox count, and cached message count |
| `GET` | `/v1/accounts` | Paginated mailbox list and latest sync status (secrets omitted) |
| `POST` | `/v1/inbox/sync` | Sync a single mailbox or concurrently sync all connected mailboxes |
| `GET` | `/v1/inbox/sync/status` | Live progress, success/failure counts, and error details for batch sync |
| `POST` | `/v1/inbox/sync/cancel` | Cancel an active batch inbox sync |
| `GET` | `/v1/inbox/messages` | Search and paginate synchronized inbox messages |
| `GET` | `/v1/inbox/message` | Fetch full message body (plain text + HTML) with extracted verification code |
| `GET` | `/v1/inbox/latest` | Fetch the latest email and extracted verification code (`refresh=1` for live sync) |
| `POST` | `/v1/send` | Send a plain-text or HTML email from a connected mailbox |
| `GET` | `/v1/customers` | Paginated customer directory |
| `GET` | `/v1/templates` | Paginated saved templates |
| `GET / POST` | `/v1/tasks` | List delivery tasks or create a new concurrent send task |
| `POST` | `/v1/tasks/{id}/start\|pause\|resume\|cancel` | Start, pause, resume, or cancel a delivery task |

---

## Project Structure

```text
MailDesk/
├── app/                 # Go backend, SQLite store, OAuth/SMTP/IMAP & task scheduler
│   ├── email_templates/ # Built-in responsive HTML email templates
│   └── site/            # Embedded pre-built frontend assets
├── web/                 # Vue 3 + Vite frontend source and unit tests
├── tools/               # Build, CSS lint, and packaging helper scripts
├── go.mod / go.sum      # Go module dependencies
└── LICENSE              # MIT License
```

---

## Security & Privacy

- **Loopback-Only Binding**: The Web UI and REST API bind strictly to `127.0.0.1:23180` and reject cross-site browser requests.
- **Encrypted Local Storage**: OAuth tokens, SMTP authorization codes, task bodies, and cached inbox content are encrypted at rest via native Windows **DPAPI** inside local SQLite.
- **No Silent Re-Sends**: Every queue claim and delivery log is persisted atomically prior to submission; failed or uncertain items are never silently retried.
- **Responsible Use**: Only send emails to consenting or legitimately collected recipients, and follow all applicable email provider terms and anti-spam regulations.

---

## License

Released under the [MIT License](./LICENSE). Third-party dependency notices are listed in [THIRD_PARTY.txt](./THIRD_PARTY.txt) and [LICENSE-MSAL.txt](./LICENSE-MSAL.txt).

---

## Sponsor

Special thanks to our sponsor for providing **AI model tokens and API quota** supporting the development, testing, and maintenance of this project:

<table>
  <tr>
    <td align="center" width="96">
      <a href="https://api.wanshwu.cn/" target="_blank" rel="noopener noreferrer">
        <img src="./docs/sponsor-wanshwu.jpg" width="68" height="68" alt="Wanshwu AI" />
      </a>
    </td>
    <td>
      <strong><a href="https://api.wanshwu.cn/" target="_blank" rel="noopener noreferrer">Wanshwu AI · AI API Gateway</a></strong><br />
      Sponsoring <strong>AI model tokens &amp; API credits</strong> for this project. A unified multi-model AI API gateway compatible with OpenAI, Anthropic, and Gemini protocols, featuring high-speed streaming, model pricing comparison, and one-stop developer integration.<br />
      Website: <a href="https://api.wanshwu.cn/" target="_blank" rel="noopener noreferrer">https://api.wanshwu.cn/</a><br />
      Community Group: <a href="https://t.me/wanshwu_ai" target="_blank" rel="noopener noreferrer">https://t.me/wanshwu_ai</a>
    </td>
  </tr>
</table>
