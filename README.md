# just-short-it

This project is a highly efficient link shortener designed with focus on telemetry and data gathering, so you can get a real insight into it's performance and usage data.

# Architecture

Visitors only ever see a redirect. The diagram shows the planned production stack on a single VPS with Docker Compose behind Cloudflare.

```mermaid
---
config:
  flowchart:
    nodeSpacing: 30
    rankSpacing: 40
---
flowchart TD
    visitor[Visitor] -->|"GET /{suffix}"| cf[Cloudflare Tunnel]
    cli[CLI] -->|"HTTPS + API key"| cf
    cf --> tunnel[cloudflared]
    subgraph vps["VPS - Docker Compose"]
        tunnel --> shortener["shortener (Go)"]
        subgraph redis["Redis"]
            cache[(link cache)]
            stream[(click stream)]
        end
        shortener -->|"link lookup"| cache
        shortener -->|"click events"| stream
        shortener -->|"links, API keys"| pg[(PostgreSQL)]
        stream -->|"click events"| telemetry["telemetry (Go)"]
        telemetry -->|"batch insert"| ch[(ClickHouse)]
        grafana[Grafana] -->|"queries"| ch
        shortener -->|"container logs"| alloy[Alloy]
        shortener -->|"OTLP traces"| alloy
        alloy -->|"logs"| loki[(Loki)]
        alloy -->|"traces"| tempo[(Tempo)]
        grafana -->|"queries"| loki
        grafana -->|"queries"| tempo
    end

    classDef external fill:#f6f8fa,stroke:#8c959f,color:#1f2328
    classDef service fill:#ddf4ff,stroke:#0969da,color:#0a3069
    classDef storage fill:#fff8c5,stroke:#9a6700,color:#3b2300
    class visitor,cli,cf external
    class tunnel,shortener,telemetry,grafana,alloy service
    class cache,stream,pg,ch,loki,tempo storage
    style vps fill:none,stroke:#8c959f,stroke-dasharray: 5 5
    style redis fill:none,stroke:#9a6700
```

## Components

| Component         | Role                                                                                                |
| ----------------- | --------------------------------------------------------------------------------------------------- |
| Cloudflare Tunnel | TLS, DDoS protection, client IP and geolocation headers                                             |
| `cloudflared`     | Tunnel from Cloudflare to the VPS, so no inbound ports are open                                     |
| `shortener`       | Go service with public redirects and the link management API on separate listeners and hostnames    |
| `telemetry`       | Go worker that reads click events from Redis, enriches them, and batch-inserts them into ClickHouse |
| `cli`             | Go CLI to create, list, edit, and disable links, and to generate QR codes locally                   |
| PostgreSQL        | Links and API keys, the source of truth                                                             |
| Redis             | Link cache, click counters, and the click event stream that buffers telemetry                       |
| ClickHouse        | Click events for analytics                                                                          |
| Grafana           | Dashboards, Logs Drilldown for Loki, and trace exploration for Tempo                                |
| Loki              | Container logs of the services                                                                      |
| Tempo             | Distributed traces                                                                                  |
| Alloy             | Forwards container logs to Loki and OTLP traces to Tempo                                            |
| dbmate            | Migrations for PostgreSQL and ClickHouse                                                            |

## Redirect path

1. `shortener` looks the suffix up in Redis and falls back to PostgreSQL, filling the cache on a successful lookup.
2. It answers `302` for valid links and `404` for unknown suffixes or invalid targets.

The planned redirect flow uses `307` with `Cache-Control: no-store`, caches unknown suffixes briefly, and returns `410` for expired or disabled links.

## Planned link management

- Links will be managed from the CLI or directly over the HTTP API.
- Each person has their own API key. Only its SHA-256 hash is stored. The first key is created with a subcommand of the `shortener` binary.
- Suffixes are user-defined and normalized to lowercase.
- A link can have an expiry date and a click limit, and can be edited or disabled. Both invalidate its cache entry.

## Telemetry

Request data collection currently writes debug logs. Compose defaults `CF_ENABLED` to `false` in both environments. With `CF_ENABLED=true`, the shortener skips debug collection. Reading Cloudflare request headers is pending.

Planned collection is passive, with no JavaScript and no interstitial page. The shortener will queue click events in memory for Redis Streams, and the `telemetry` worker will write them to ClickHouse. Events will wait in Redis if ClickHouse is unavailable.

- Network: country, region, city, timezone, and ASN.
- Device: User-Agent parsed into device type, OS, and browser.
- Client Hints (`Accept-CH` with `Critical-CH`, Chromium only): device model, platform version, architecture, viewport width, DPR, memory, and connection type.
- Context: `Referer`, `Accept-Language`, `Sec-Fetch-*`, and HTTP method.
- Bots and link preview crawlers are flagged so they do not inflate the statistics.
- Operational: handling time and lookup source (Redis or PostgreSQL) in the same event.

The planned event pipeline uses an HMAC-SHA256 keyed by a secret from `.env` in place of the client IP address.

## Observability

A Compose service opts in to log collection with the `observability.logs: "true"` label. The shortener emits `DEBUG`, `INFO`, `WARN`, and `ERROR` logs to Docker. Alloy reads logs from the Docker socket for its own Compose project and forwards them to Loki with the `service_name` and `project` labels.

```mermaid
---
config:
  flowchart:
    nodeSpacing: 30
    rankSpacing: 40
---
flowchart TD
    shortener["shortener<br/>observability.logs=true"] -->|"stdout, stderr"| docker["Docker Engine<br/>json-file logs"]
    subgraph alloy["Alloy"]
        discovery["discovery.docker<br/>labelled containers"]
        relabel["discovery.relabel<br/>service_name, project"]
        source["loki.source.docker<br/>log streams"]
        write["loki.write"]
    end
    docker -->|"docker.sock"| discovery
    discovery --> relabel --> source --> write
    write -->|"logs"| loki[(Loki)]
    grafana[Grafana] -->|"LogQL"| loki

    classDef service fill:#ddf4ff,stroke:#0969da,color:#0a3069
    classDef storage fill:#fff8c5,stroke:#9a6700,color:#3b2300
    classDef step fill:#f6f8fa,stroke:#8c959f,color:#1f2328
    class shortener,grafana service
    class loki storage
    class docker,discovery,relabel,source,write step
    style alloy fill:none,stroke:#0969da
```

In Grafana, open **Drilldown → Logs**, choose **Show logs** for `shortener`, then open **Fields** and turn on **Extract fields from logs**. Filter by `outcome`, `status_code`, `link`, or the redirect `target`. The `msg` field contains the log message, including the validation reason for invalid links. Startup logs include a `port` field, and error details can appear in the `err` field. New Go `slog` attributes appear as fields once they are present in logs in the selected time range.

Log fields use `snake_case`. After a successful redirect without the Cloudflare tunnel, the `request metadata` debug log includes fields such as `user_agent`, `accepted_language`, and `http_version`.

Logs for a handled redirect request include the full short link in `link` and share the same `trace_id`. In **Explore** with **Loki** selected, open a log entry and select **View trace** to open its trace in Tempo. From the request span in Tempo, select **Related logs** to find the matching entries. If tracing cannot create a trace ID, request logs share a `request_id` that you can filter on in Loki. Cache activity is logged at `DEBUG`, successful redirects and ordinary `404` responses at `INFO`, Redis failures and invalid stored targets at `WARN`, and PostgreSQL lookup failures at `ERROR`.

Loki retains logs for 28 days.

Alloy receives traces over OTLP/HTTP and forwards them to Tempo, which retains them for 28 days. In Grafana, open **Explore**, select **Tempo**, and run the TraceQL query `{ resource.service.name = "shortener" }`. The request span shows the HTTP status. Expand it to see the Redis cache lookup and, on a cache miss, the PostgreSQL lookup and cache write for a successful redirect. Spans omit link URLs and client data.

Compose passes `OTEL_EXPORTER_OTLP_ENDPOINT=http://alloy:4318` from `.env` to `shortener`. The shortener appends `/v1/traces` to this base URL and exports spans in batches in the background. The Alloy listener is available within Compose. Set `OTEL_EXPORTER_OTLP_ENDPOINT` in the environment when running the binary directly.

# Deployment

Copy `.env.example` to `.env` and fill it in. Set `DB_NAME`, `DB_USER` and `DB_PASSWD` before the first PostgreSQL start. Set `REDIS_PASSWD` and `GRAFANA_ADMIN_PASSWD` in both environments. Production requires passwords that differ from the examples and a Cloudflare tunnel token.

| Development   | Production             | Role                                                                   |
| ------------- | ---------------------- | ---------------------------------------------------------------------- |
| `make dev`    | `make prod`            | Checks prerequisites, applies PostgreSQL migrations and starts the stack |
| `make status` | `make status ENV=prod` | Checks the stack, database health and migration result                   |
| `make update` | `make update ENV=prod` | Pulls the latest commit and deploys it with migrations                   |
| `make down`   | `make down ENV=prod`   | Stops the stack. Add `VOLUME=1` to also remove its volumes              |

Development uses `docker-compose.dev.yml` and the `just-short-it-dev` Compose project. Production uses `docker-compose.prod.yml` and keeps the `just-short-it` project and its existing volumes. Production commands include the `cloudflared` tunnel. Use `ENV=prod` in place of `TUNNEL=1` for `status` and `update`.

To run both projects on one host, use separate checkouts with different host ports in each `.env`.

When updating an existing deployment, add `OTEL_EXPORTER_OTLP_ENDPOINT=http://alloy:4318` to `.env` before starting the new stack. After the update, restart Grafana with `docker compose -f docker-compose.dev.yml restart grafana` or `docker compose -f docker-compose.prod.yml restart grafana` to load the Tempo data source.
