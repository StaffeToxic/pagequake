# 001: pagination under mutation

**Goal.** Tell whether a client walking a *live* paginated HTTP API loses or repeats records when rows
are created or deleted between two page requests, and show the smallest sequence that proves it.

## Contract
- A trial creates N seeds, walks once undisturbed to learn their order, then walks again applying a schedule.
- A schedule is a list of `(after page, operation)`. Operations: `create`, `delete-first-seen`,
  `delete-last-seen`, `delete-next-unseen`.
- Schedules are tried by increasing length, so the first one that shows a kind of violation has minimal length.
- Violations: `LOST` (seed never deleted, never served), `DUPLICATE` (served more than once),
  `LOOP` (walk never ends), `ERROR` (HTTP error status mid-walk).

## Safety (non-negotiable)
- Only records created by the current run are ever deleted.
- Non-loopback targets are refused without `-allow-remote`; redirects and next links never leave the host.
- Cleanup also runs on failure and Ctrl-C; anything left behind is reported by id.

## Acceptance
- SC-001 offset demo: LOST and DUPLICATE, one mutation each. SC-002 keyset demo: no violation.
- SC-003 tie demo: LOST with zero mutations. SC-004 anchor demo: violation after deleting the anchor row.
- SC-005 pre-existing rows survive a run and no seed is left.

## Decisions
- Enumerate short schedules instead of random fuzzing plus shrinking: deterministic, minimal by construction.
- Judge only our own seeds: other clients may legitimately change everything else.

## Prior art (GitHub search, 2026-12-23)
`edilec/api-pagination-tester` walks in-memory mocks; `LamarJacky/ghostrows` analyses queries statically.
No live black-box tool that mutates between pages was found. Search is evidence, not proof, of novelty.
