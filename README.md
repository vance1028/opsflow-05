# opsflow

opsflow is a field maintenance operations backend written in pure Go with no
third party dependencies. It tracks maintenance work orders through a fixed
lifecycle, reserves spare parts from warehouses, turns the maintenance calendar
into SLA deadlines and executes batches of lifecycle jobs.

Everything is kept in an in-memory store that is preloaded with a small demo
data set, so the HTTP API and the CLI are usable straight after a build.

## Layout

| Package | Responsibility |
| --- | --- |
| `internal/model` | Domain types: work orders, sites, assets, parts, technicians |
| `internal/store` | In-memory persistence with clone-on-read semantics |
| `internal/workorder` | Lifecycle state machine, holds, labels, bulk import |
| `internal/inventory` | Stock reservations and warehouse pick lists |
| `internal/sla` | Working calendar and service level deadlines |
| `internal/report` | Fleet summary, per site backlog, per id digest |
| `internal/runner` | Bounded parallel job execution with retries |
| `internal/dispatch` | Batch planning and the lifecycle job handler |
| `internal/exportx` | CSV and JSON rendering |
| `internal/api` | HTTP surface |
| `cmd/opsflow` | Command line entry point |

## Build and test

```sh
export GOTOOLCHAIN=local
go build ./...
go vet ./...
go test ./... -count=1
```

## Command line

```sh
go run ./cmd/opsflow version
go run ./cmd/opsflow report -format json
go run ./cmd/opsflow backlog -site SITE-NORTH
go run ./cmd/opsflow queue
go run ./cmd/opsflow stock -warehouse WH-NORTH
go run ./cmd/opsflow digest -orders WO-0001,WO-0002
go run ./cmd/opsflow picklist -warehouse WH-NORTH -staging P-GLOVES:2 -orders WO-0001,WO-0002
go run ./cmd/opsflow run -kind dispatch -site SITE-NORTH -workers 2 -attempts 3
go run ./cmd/opsflow serve -addr 127.0.0.1:8317
```

The `serve` subcommand listens on a loopback address by default and exposes the
API without authentication, so it is meant for local use only.

## HTTP endpoints

| Method | Path |
| --- | --- |
| GET | `/healthz` |
| GET | `/api/workorders` |
| POST | `/api/workorders` |
| POST | `/api/workorders/import` |
| GET | `/api/workorders/{id}` |
| POST | `/api/workorders/{id}/transition` |
| POST | `/api/workorders/{id}/schedule` |
| POST | `/api/workorders/{id}/assign` |
| POST | `/api/workorders/{id}/block` |
| POST | `/api/workorders/{id}/resume` |
| PUT | `/api/workorders/{id}/labels` |
| POST | `/api/workorders/{id}/parts` |
| GET | `/api/sites` |
| GET | `/api/sites/{id}/backlog` |
| GET | `/api/report/summary` |
| POST | `/api/report/digest` |
| GET | `/api/inventory/{warehouse}` |
| POST | `/api/routes/picklists` |
| POST | `/api/batches/run` |

## Lifecycle

```
draft -> scheduled -> dispatched -> in_progress -> completed
                          |             |
                          +-> blocked <-+
```

`draft`, `scheduled`, `dispatched` and `blocked` can also move to `cancelled`.
`completed` and `cancelled` are terminal. A hold is created with the `block`
endpoint and cleared with the `resume` endpoint, which returns the work order to
the status it was blocked in and accumulates the minutes it spent on hold so the
SLA clock can be paused for them.

## Error handling

Service failures carry the sentinels declared in `internal/errs` so that
callers can classify them with `errors.Is`. The HTTP layer maps them onto status
codes, and the job runner uses them to decide whether another attempt is worth
it.
