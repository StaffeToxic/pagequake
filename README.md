# pagequake

[![ci](https://github.com/StaffeToxic/pagequake/actions/workflows/ci.yml/badge.svg)](https://github.com/StaffeToxic/pagequake/actions/workflows/ci.yml)
[![license: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

**Does your paginated API lose records when the data changes between page 1 and page 2?**

pagequake walks a live HTTP API, changes the data between page requests, and prints the shortest
sequence that makes a record vanish or show up twice. One Go binary, standard library only.

![pagequake finds record 73, which was updated between two pages and never served](docs/demo.svg)

Record 73 existed the whole time, yet a client reading every page never receives it.

## Try it in a minute

Download a binary for Linux, macOS or Windows from the
[latest release](https://github.com/StaffeToxic/pagequake/releases/latest), or build it with Go:

```sh
go install github.com/StaffeToxic/pagequake@latest
```

Then try it on the sample API:

```sh
git clone https://github.com/StaffeToxic/pagequake && cd pagequake

pagequake demo                        # sample API on 127.0.0.1:8099
pagequake run examples/offset.json    # in another terminal
```

The demo serves the same collection through five strategies:

| Example | How it pages | What pagequake finds |
|---|---|---|
| `offset` | `LIMIT/OFFSET` | a deletion loses a record, an insertion repeats one |
| `tie` | cursor over a non-unique column | records lost with no change at all |
| `anchor` | looks the cursor row up | restarts when that row is deleted |
| `recent` | cursor over the update time | an updated record is lost |
| `keyset` | cursor over a unique, fixed column | nothing |

## Test your own API

Describe it in a JSON file:

```json
{
  "base_url": "http://localhost:3000",
  "headers": {"Authorization": "Bearer $API_TOKEN"},
  "list":   {"path": "/orders", "items": "data", "style": "cursor", "param": "after",
             "next_cursor": "meta.next", "limit_param": "limit", "limit": 3},
  "create": {"path": "/orders", "body": {"reference": "test-{{n}}"}},
  "update": {"path": "/orders/{id}", "body": {"reference": "changed-{{n}}"}},
  "delete": {"path": "/orders/{id}"}
}
```

- `style` is `page`, `offset`, `cursor` or `link` (the `Link: rel="next"` header).
- `items`, `next_cursor` and `id` are dotted paths into the response. `id` defaults to `id`.
- `{{n}}` becomes a unique number. `$API_TOKEN` comes from the environment, so secrets stay out of the file.
- `update` is optional.

| Command | Writes? | Finds |
|---|---|---|
| `pagequake run config.json` | yes | `LOST`, `DUPLICATE`, `LOOP`, `ERROR` |
| `pagequake scan config.json` | no, only `GET` | `DUPLICATE`, `LOOP` |

> [!WARNING]
> `run` creates records in the API and then deletes them. It never deletes or updates a record it did not
> create, and it refuses any host other than loopback unless you pass `-allow-remote`.

## In CI

The exit status is 0 when nothing is wrong, 1 when a violation is found and 2 when the test could not run.

```yaml
- run: go install github.com/StaffeToxic/pagequake@latest
- run: pagequake run -format markdown pagequake.json >> "$GITHUB_STEP_SUMMARY"
```

`-format json` is there for scripts.

## How it works

```mermaid
flowchart LR
  A[Create seed records] --> B[Walk undisturbed<br>and learn the order]
  B --> C[Walk again, changing<br>data between pages]
  C --> D{Every untouched seed<br>served exactly once?}
  D -->|no| E[Report the sequence]
  D -->|yes| F[Try the next sequence,<br>shortest first]
  F --> C
```

Sequences are tried from shortest to longest instead of at random, so the first one that fails is already
minimal and the result is repeatable.

## Limits

- A clean result covers sequences of up to `-depth` changes (default 2), not every possible one.
- Only records created by the run are judged. A record that was updated may be served twice: feeds sorted by
  update time do that on purpose.
- HTTP 429 is retried up to 3 times, honouring `Retry-After`.

Design notes and the projects closest to this one are in [`specs/`](specs/).
