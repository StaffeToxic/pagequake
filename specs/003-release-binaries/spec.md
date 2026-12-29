# 003: release binaries

## Problem
Trying pagequake requires a Go toolchain, although it is a single binary that also suits projects in other languages.

## Contract
- A tag `v*` publishes archives for Linux and macOS (amd64, arm64) and Windows (amd64), with `SHA256SUMS.txt`
  and a build provenance attestation. A manual run of the workflow builds everything and publishes nothing.
- `pagequake version` prints the tag in a release and the module version after `go install`.
- Every archive is `.tar.gz`: Windows 10 and later ship `tar`, so one format is enough.

## Acceptance
- SC-001 the five archives build from one script. SC-002 the Linux binary reports the tag before publication.
- SC-003 no third-party dependency or release tool is added.
