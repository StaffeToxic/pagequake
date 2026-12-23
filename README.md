# pagequake

Finds out whether a live paginated API loses or repeats records when rows are created or deleted
between two page requests, and prints the shortest sequence that proves it. Go standard library only.

```
go build
./pagequake demo                        # sample API with three broken strategies and a sound one
./pagequake run examples/offset.json    # in another terminal
```

```
LOST  33
  page 1 -> [36 35 34]
    delete 36 (delete-first-seen)
  page 2 -> [32 31 30]
```

Point a config like those in `examples/` at your own API; styles are `page`, `offset`, `cursor` and `link`.
`$VAR` in the config is read from the environment, which keeps tokens out of the file.
Exit status: 0 no violation, 1 violation, 2 could not run.

**It writes to the API.** It creates records and deletes only those it created. Hosts other than loopback
need `-allow-remote`. A clean result covers schedules up to `-depth` (default 2), not every possible one.
Design and prior art: `specs/001-pagination-under-mutation/spec.md`.
