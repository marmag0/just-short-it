# just-short-it

This project is a highly efficient link shortener designed with focus on telemetry and data gathering, so you can get a real insight into it's performance and usage data.

# Architecture

There is no frontend. Links are managed from a CLI client over an HTTP API or direct API calls with token for authorization.
Visitors only ever see a redirect. Everything runs on a single VPS with Docker Compose behind Cloudflare.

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
        shortener -->|"logs, traces"| alloy[Alloy]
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
| Grafana           | Dashboards on top of ClickHouse, Loki, and Tempo                                                    |
| Loki              | Container logs of the services                                                                      |
| Tempo             | OpenTelemetry traces of the services                                                                |
| Alloy             | Collects container logs and OTLP traces and forwards them to Loki and Tempo                         |
| dbmate            | Migrations for PostgreSQL and ClickHouse                                                            |

## Redirect path

1. `shortener` looks the suffix up in Redis and falls back to PostgreSQL, filling the cache. Unknown suffixes are cached briefly as well.
2. It answers `307` with `Cache-Control: no-store`, so every click reaches the server. Unknown suffixes get `404`, expired or disabled links get `410`.
3. The click event goes to an in-memory queue and from there to a Redis Stream. The visitor never waits for telemetry.
4. `telemetry` consumes the stream and writes to ClickHouse. If ClickHouse is down, events wait in Redis and redirects keep working.

## Link management

- Each person has their own API key. Only its SHA-256 hash is stored. The first key is created with a subcommand of the `shortener` binary.
- Suffixes are user-defined and normalized to lowercase.
- A link can have an expiry date and a click limit, and can be edited or disabled. Both invalidate its cache entry.

## Telemetry

Collection is passive, with no JavaScript and no interstitial page:

- Network: country, region, city, timezone, and ASN.
- Device: User-Agent parsed into device type, OS, and browser.
- Client Hints (`Accept-CH` with `Critical-CH`, Chromium only): device model, platform version, architecture, viewport width, DPR, memory, and connection type.
- Context: `Referer`, `Accept-Language`, `Sec-Fetch-*`, and HTTP method.
- Bots and link preview crawlers are flagged so they do not inflate the statistics.
- Operational: handling time and lookup source (Redis or PostgreSQL) in the same event.

Client IP addresses are never stored raw. `shortener` replaces them with an HMAC-SHA256 keyed by a secret from `.env` before the event leaves the process.

## Observability

A Compose service opts in to log collection with the `observability.logs: "true"` label and sends its traces over OTLP. Alloy is the only collector. The arrows follow the data.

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
        receiver["otelcol.receiver.otlp<br/>gRPC, HTTP"]
        batch["otelcol.processor.batch"]
        exporter["otelcol.exporter.otlp"]
    end
    docker -->|"docker.sock"| discovery
    discovery --> relabel --> source --> write
    shortener -->|"OTLP traces"| receiver
    receiver --> batch --> exporter
    write -->|"logs"| loki[(Loki)]
    exporter -->|"traces"| tempo[(Tempo)]
    loki -->|"LogQL"| grafana[Grafana]
    tempo -->|"TraceQL"| grafana

    classDef service fill:#ddf4ff,stroke:#0969da,color:#0a3069
    classDef storage fill:#fff8c5,stroke:#9a6700,color:#3b2300
    classDef step fill:#f6f8fa,stroke:#8c959f,color:#1f2328
    class shortener,grafana service
    class loki,tempo storage
    class docker,discovery,relabel,source,write,receiver,batch,exporter step
    style alloy fill:none,stroke:#0969da
```

- Alloy reads the Docker socket read-only and tags every log line with `service_name` and `project`.
- App services share only the `collector` network with Alloy. Loki, Tempo, and Grafana stay on the `observability` network.
- Grafana links a `trace_id` in a log line to its trace in Tempo, and a trace back to its logs in Loki.

Logs and traces are retained for `28 days`.

# Deployment

Copy `.env.example` to `.env` and fill it in. Production requires a Cloudflare tunnel token and a Grafana password that differs from the example.

| Development   | Production             | Role                                                                   |
| ------------- | ---------------------- | ---------------------------------------------------------------------- |
| `make dev`    | `make prod`            | Checks prerequisites and starts the stack                              |
| `make status` | `make status ENV=prod` | Checks that the containers run and that `shortener` and Grafana answer   |
| `make update` | `make update ENV=prod` | Pulls the latest commit and deploys it                                 |
| `make down`   | `make down ENV=prod`   | Stops the stack. Add `VOLUME=1` to also remove its volumes              |

Development uses `docker-compose.dev.yml` and the `just-short-it-dev` Compose project. Production uses `docker-compose.prod.yml` and keeps the `just-short-it` project and its existing volumes. Production commands include the `cloudflared` tunnel. Use `ENV=prod` in place of `TUNNEL=1` for `status` and `update`.

To run both projects on one host, use separate checkouts with different host ports in each `.env`.
