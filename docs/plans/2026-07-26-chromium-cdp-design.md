# Chromium CDP CLI Design

Status: not implemented. The repo pivoted to the Fastwork seller CLI and MCP server; this plan is kept for reference.

## Goals

Build Linux CLI that installs versioned Chrome for Testing releases, launches browser with CDP, and captures full request/response metadata and bodies. Keep browser management in `fastworks-mcp`; keep reusable CDP capture and proxy logic in `cdp-logs`.

## Repository Layout

During initial development repositories are siblings:

```text
fastworks-mcp/
cdp-logs/
```

`fastworks-mcp/go.work` connects both modules. `cdp-logs` can later move into main repository as Git submodule without mixing module ownership.

## Responsibilities

### fastworks-mcp

- Resolve latest stable or exact Chrome for Testing version.
- Download and extract Linux archive into `~/.cache/fastworks/chromium/<version>`.
- List, resolve, and remove installed versions.
- Launch browser with isolated profile and loopback-only random CDP port.
- Wait for `/json/version`, print machine-readable endpoint data, and manage signals.
- Start attached CDP observer by default.
- Optionally start CDP WebSocket proxy.
- Support foreground and detached worker lifecycles.

### cdp-logs

- Connect directly to browser-level CDP WebSocket endpoint.
- Discover existing targets and attach to new targets.
- Enable Network domain for each session.
- Correlate requests, redirects, responses, failures, and bodies.
- Store JSONL records and binary or large bodies as files.
- Expose direct observer and transparent WebSocket proxy APIs.
- Remain independent of browser download and process lifecycle.

## Commands

```text
fastworks install [--version VERSION]
fastworks launch [--version VERSION] [--detach] [--proxy] [--log-dir DIR]
fastworks path [--version VERSION]
fastworks versions
fastworks remove VERSION
```

Latest stable is default. Launch installs missing version automatically.

## Capture Format

Each run creates:

```text
log-dir/
├── events.jsonl
├── session.json
└── bodies/
    └── <sha256>.<extension>
```

JSONL records carry timestamps, target/session IDs, request IDs, URL, method, status, MIME type, request and response headers, POST data, redirect chain, failure details, body reference, encoding, and size. Text bodies can remain inline below threshold. Binary or large bodies use hashed files. Default per-body limit is 10 MiB.

## Proxy

Proxy accepts downstream CDP WebSocket clients, forwards protocol messages upstream, and records commands, responses, and events. IDs remain unchanged. Observer mode remains available independently, so consumers need not connect through proxy.

## Lifecycle

Foreground mode owns browser, observer, proxy, and profile. Context cancellation or OS signal shuts all resources down. Detached mode re-executes hidden worker process, writes PID/state data, and returns endpoint information after worker reports readiness.

## Safety and Errors

CDP and proxy bind to `127.0.0.1`. Capture directories use `0700`; files use `0600`. Full headers and bodies can contain credentials or personal data. Optional redaction supports `Authorization`, `Cookie`, and `Set-Cookie`. Body retrieval failures become diagnostic records rather than fatal process errors.

Errors distinguish invalid arguments, version lookup, download, extraction, launch, CDP connection, body limits, and proxy shutdown.

## Testing

`cdp-logs` uses unit tests for event correlation, body classification/storage, redaction, JSONL output, and proxy forwarding; fake WebSocket CDP servers cover observer/proxy behavior. `fastworks-mcp` uses injected HTTP, filesystem, archive, process, and clock boundaries. Opt-in end-to-end tests launch local Chrome against local HTTP fixtures and verify captured headers and bodies.
