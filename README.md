# Tech Trainer

A lightweight web application and Progressive Web App (PWA) for technical interview preparation and software engineering practice. It delivers single- and multiple-choice questions, code analysis tasks, and automated explanations generated via the Google Gemini API.

Designed for low-resource deployments (< 15 MB RAM in production) using a single Go binary with embedded SQLite storage and a static Vue 3 frontend.

---

## Architecture

### Backend
- **Runtime:** Go 1.23 (`chi` HTTP router, standard library concurrency).
- **Database:** Embedded SQLite (`modernc.org/sqlite`, `CGO_ENABLED=0`) in WAL mode.
- **Container:** Multi-stage Docker build (`node:20-alpine` -> `golang:1.23-alpine` -> `alpine:3.20`) running as a non-root user (`appuser`, UID/GID `1000`).

### AI Generation Worker
- **Provider:** Google Gemini REST API with ordered model fallback (`gemini-3-flash-preview`, `gemini-3.5-flash-lite`) and rate-limit pacing.
- **Scheduling:** Periodic buffer check (default: every 4 hours) plus manual trigger via the API/UI.
- **Buffer Management:** Automatically generates question batches (default: 50) when unanswered questions in any category drop below the configured threshold (default: 15).
- **Deduplication:** SHA-256 content hashing over normalized question text and code snippets prevents duplicate entries.
- **Question Format:** Supports 1 to 4 correct answers per question, calibrated across Junior (2/3) and Middle (1/3) difficulty levels, with randomized option ordering.

### Frontend
- **Stack:** Vue 3, TypeScript, Vite, Tailwind CSS, PrismJS.
- **Capabilities:**
  - Syntax-highlighted code blocks with clipboard copy and fill-in-the-blank rendering.
  - Offline question caching and PWA installation support.
  - Per-category management with custom prompt instructions.
  - Detailed explanations for both correct and incorrect answer options.
  - Progress tracking (daily streak, accuracy rate, and per-category statistics).

---

## Project Structure

```text
tech-trainer/
├── cmd/
│   └── server/
│       └── main.go              # Entrypoint, HTTP server, and SPA static handler
├── internal/
│   ├── ai/
│   │   └── ai.go                # Provider interface and prompt builders
│   ├── api/
│   │   └── handlers.go          # REST API endpoints
│   ├── config/
│   │   └── config.go            # Environment configuration loader
│   ├── db/
│   │   ├── db.go                # SQLite schema, migrations, and queries
│   │   └── db_test.go           # Database unit tests
│   ├── gemini/
│   │   ├── client.go            # Gemini API client with model cascade fallback
│   │   └── client_test.go       # Client unit tests
│   ├── models/
│   │   └── models.go            # Domain models and DTOs
│   └── worker/
│       └── worker.go            # Periodic and threshold-based generation worker
├── frontend/
│   ├── public/                  # PWA manifest, icons, and static assets
│   └── src/
│       ├── components/          # UI components (CodeBlock, ModalDialog)
│       ├── api.ts               # Backend API client
│       ├── offline.ts           # Local offline cache logic
│       ├── App.vue              # Root application view
│       └── main.ts              # Application bootstrap
├── data/                        # Persistent SQLite database volume (gitignored)
├── .env.example                 # Environment variable template
├── Dockerfile                   # Multi-stage container build
└── docker-compose.yml           # Container deployment definition
```

---

## Configuration

Copy `.env.example` to `.env` and set the required values:

```bash
cp .env.example .env
chmod 600 .env
```

| Variable | Default | Description |
| --- | --- | --- |
| `PORT` | `8080` | Internal HTTP server port. |
| `DB_PATH` | `/data/trainer.db` | Path to the SQLite database file. |
| `GEMINI_API_KEY` | *(required)* | Google Gemini API key. |
| `GEMINI_MODEL` | `gemini-3-flash-preview,gemini-3.5-flash-lite` | Comma-separated model cascade order. |
| `GEMINI_BASE_URL` | `https://generativelanguage.googleapis.com/v1beta` | Gemini API base URL. |
| `CHECK_INTERVAL_HOURS` | `4` | Interval between automated buffer checks. |
| `MIN_CATEGORY_BUFFER` | `15` | Minimum unanswered questions per category before replenishment. |
| `BATCH_SIZE` | `50` | Number of questions requested per generation batch. |
| `LOG_LEVEL` | `info` | Logging verbosity level. |

---

## Deployment

### Prerequisites
- Docker and Docker Compose v2.
- A valid Google Gemini API key.

### Quick Start

```bash
git clone https://github.com/PetroProg/tech-trainer.git
cd tech-trainer
cp .env.example .env
# Edit .env and set GEMINI_API_KEY
docker compose up -d --build
```

By default, `docker-compose.yml` binds port `8080` exclusively to `127.0.0.1` (`127.0.0.1:8080:8080`) with container limits of `0.80` CPU and `120M` memory. Expose externally through a reverse proxy or private mesh VPN (e.g., Tailscale Serve).

### Operations

```bash
# View container logs
docker logs -f tech-trainer

# Monitor resource usage
docker stats tech-trainer
```

---

## Development

### Backend Tests
```bash
go test ./...
```

### Frontend Build
```bash
cd frontend
npm install
npm run build
```

---

## License

Licensed under the MIT License. See [LICENSE](./LICENSE) for details.
