# 002: updates, read-only scan, rate limits, Markdown

## Contract
- Optional `update` config adds `update-first-seen` and `update-next-unseen`. An updated record must still be
  served, but serving it again is not a violation: feeds sorted by update time do that on purpose.
- `pagequake scan` only sends GET requests, needs no `create`/`delete`, and is therefore allowed on remote hosts.
  It reports DUPLICATE and LOOP. It cannot report LOST, because nothing tells it what should have been served.
- HTTP 429 is retried up to 3 times, honouring `Retry-After` in seconds up to 30.
- `-format text|json|markdown`; `-json` stays as a shorthand.

## Acceptance
- SC-001 `recent` demo: LOST with one update. SC-002 scan never writes. SC-003 a 429 does not become a finding.
