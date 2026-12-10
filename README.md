# just-short-it

A fast link shortener with built-in request logging and tracing.

## Architecture

The production stack runs on a single VPS with Docker Compose behind Cloudflare.

```mermaid
---
config:
  flowchart:
    nodeSpacing: 30
    rankSpacing: 40
---
flowchart TD
    visitor[Visitor] -->|"GET /{suffix}"| cf[Cloudflare Tunnel]
    cli[CLI] -.->|"planned HTTPS API"| cf
    cf --> tunnel[cloudflared]
    subgraph vps["VPS"]
        tunnel --> shortener["shortener (Go)"]
        shortener -->|"link cache"| redis[(Redis)]
        shortener -->|"link lookup on cache miss"| pg[(PostgreSQL)]
        shortener -->|"logs and OTLP traces"| alloy[Alloy]
        alloy -->|"logs"| loki[(Loki)]
        alloy -->|"traces"| tempo[(Tempo)]
        loki --> grafana[Grafana]
        tempo --> grafana
    end

    classDef external fill:#f6f8fa,stroke:#8c959f,color:#1f2328
    classDef service fill:#ddf4ff,stroke:#0969da,color:#0a3069
    classDef storage fill:#fff8c5,stroke:#9a6700,color:#3b2300
    class visitor,cli,cf external
    class tunnel,shortener,grafana,alloy service
    class redis,pg,loki,tempo storage
    style vps fill:none,stroke:#8c959f,stroke-dasharray: 5 5
```

## Components

| Component         | Role                                                              |
| ----------------- | ----------------------------------------------------------------- |
| Cloudflare Tunnel | TLS and DDoS protection                                           |
| `cloudflared`     | Connects the VPS to Cloudflare without opening inbound ports      |
| `shortener`       | Go service that resolves short links and redirects visitors       |
| `cli`             | Planned Go CLI for managing links and generating QR codes locally |
| PostgreSQL        | Source of truth for links                                         |
| Redis             | Link cache                                                        |
| Grafana           | Reads logs from Loki and traces from Tempo                        |
| Loki              | Container logs                                                    |
| Tempo             | Distributed traces                                                |
| Alloy             | Sends container logs to Loki and OTLP traces to Tempo             |
| dbmate            | Applies PostgreSQL migrations                                     |

## Redirect path

1. `shortener` looks up the suffix in Redis and queries PostgreSQL on a cache miss.
2. It returns `302` for a valid link, `404` for an invalid suffix, unknown link, or invalid target, and `500` if the database lookup fails.
3. After a successful redirect on a cache miss, it caches the target in Redis.

The planned redirect flow uses `307` with `Cache-Control: no-store`, briefly caches unknown suffixes, and returns `410` for expired or disabled links.

## Link Management

- Links will be managed through the CLI or directly through the HTTP API, including the BFF API.
- The management API and public redirects will use separate listeners and hostnames.
- Each user will have an API key. The service will store only its SHA-256 hash in PostgreSQL. A `shortener` subcommand will create the first key.
- Users will choose their own suffixes. The service will normalize them to lowercase.
- Links can have an expiry date and a click limit. Editing or disabling a link invalidates its cache entry.

## Telemetry

- `CF_ENABLED=false` is the Compose default in both environments. After a successful redirect, `shortener` logs request metadata at `DEBUG`, including browser, OS, device and bot flags, referrer, and HTTP version.
- `CF_ENABLED=true` skips standard request metadata collection. Cloudflare header support is planned.

## Observability

- Alloy collects Docker logs from services with `observability.logs: "true"` in its Compose project. It labels the logs with `service_name` and `project` before sending them to Loki.
- `shortener` sends traces to Alloy in batches over OTLP/HTTP. It appends `/v1/traces` to `OTEL_EXPORTER_OTLP_ENDPOINT`. Set this variable in the environment when running the binary directly.
- Loki and Tempo retain data for 28 days.

### Logs

- In Grafana, go to **Drilldown → Logs**, select **Show logs** for `shortener`, and enable **Fields → Extract fields from logs**.
- Filter by `outcome`, `status_code`, `link`, or `target`. Fields use `snake_case`. Read `msg` for the log message and `err` for error details.
- Cache activity is logged at `DEBUG`, redirects and ordinary `404` responses at `INFO`, Redis failures and invalid stored targets at `WARN`, and PostgreSQL lookup failures at `ERROR`.
- In **Explore → Loki**, select **View trace** on a request log to open its trace. Request logs share a `trace_id` or fall back to `request_id` when no trace ID is available.

### Traces

- In **Explore → Tempo**, run `{ resource.service.name = "shortener" }`.
- The request span shows the HTTP status. Expand it to see the Redis lookup and any PostgreSQL lookup or cache write. Spans omit link URLs and client data.
- Select **Related logs** on the request span to open the matching Loki entries.

## Deployment

1. **Configure.** Copy `.env.example` to `.env`.
   - Set `DB_NAME`, `DB_USER`, and `DB_PASSWD` before PostgreSQL starts for the first time. Set `REDIS_PASSWD` and `GRAFANA_ADMIN_PASSWD` in both environments.
   - For production, replace the example passwords and set `CLOUDFLARE_TUNNEL_TOKEN`.
   - To run both stacks on one host, use separate checkouts and distinct host ports in each `.env`.
2. **Start.** Run `make dev` for `just-short-it-dev` or `make prod` for `just-short-it`. Both check prerequisites and apply PostgreSQL migrations. Production also starts `cloudflared` and uses the existing `just-short-it` volumes.
3. **Check.** Run `make status` for development or `make status ENV=prod` for production to check the services, database health, and migration result.
4. **Update.** Run `make update` or `make update ENV=prod` to pull the latest commit and redeploy with migrations.
   - If the deployment predates Tempo, add `OTEL_EXPORTER_OTLP_ENDPOINT=http://alloy:4318` to `.env` before updating.
   - After that upgrade, restart Grafana to load the Tempo data source. Run `docker compose -f docker-compose.dev.yml restart grafana` for development or `docker compose -f docker-compose.prod.yml restart grafana` for production.
5. **Stop.** Run `make down` or `make down ENV=prod`. Add `VOLUME=1` to also delete the selected stack's volumes.
