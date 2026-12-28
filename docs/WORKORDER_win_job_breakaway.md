# WORKORDER — Windows Job Object breakaway for detached spawns — 2026-12-26

## Problem

Field report: *"`bxw launch`/`bxw login` processes are terminated by the Windows
Job Object when an agent's shell command exits unless `__daemon` is held open
separately."*

When bxw is driven by an agent/CI harness, the launching shell is usually
assigned to a **Job Object** created with `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`.
Every process in that job is force-terminated the instant the job handle closes
— i.e. the moment the agent's shell command returns. The bxw daemon and the
browser it drives inherit that job, so they die between tool calls, wiping the
CDP session and the open tabs.

`DETACHED_PROCESS` and `CREATE_NEW_PROCESS_GROUP` (what the three Windows spawn
paths used before this change) control console/signal grouping only. **Neither
escapes a Job Object.** The sole documented escape is the
`CREATE_BREAKAWAY_FROM_JOB` creation flag.

## Constraints that make this non-trivial

1. `CREATE_BREAKAWAY_FROM_JOB` only works if the job was created with
   `JOB_OBJECT_LIMIT_BREAKAWAY_OK`. If the job forbids breakaway and the flag is
   passed anyway, **`CreateProcess` fails with `ERROR_ACCESS_DENIED`** — i.e.
   blindly adding the flag would break launching in some environments.
2. If the job sets `JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK`, children break away
   automatically and the flag must **not** be passed.
3. The policy can, in principle, change between the moment we inspect it and the
   moment we spawn.
4. Some jobs permit no breakaway at all; escape is simply impossible there.

## Design

A small, job-aware spawn layer, applied uniformly to all detached spawns.

### Decision function (pure, unit-tested)

`breakawayModeForLimits(inJob bool, limitFlags uint32) jobBreakawayMode`

| job state                         | mode                | pass flag? |
|-----------------------------------|---------------------|------------|
| not under any job                 | `breakawayNotInJob` | no         |
| `SILENT_BREAKAWAY_OK` set         | `breakawaySilent`   | no (auto)  |
| `BREAKAWAY_OK` set (not silent)   | `breakawayExplicit` | **yes**    |
| job forbids breakaway             | `breakawayBlocked`  | no         |

Silent takes precedence over explicit. The function is free of syscalls so it
can be exhaustively tested on any OS/CI without constructing a real job.

### Runtime detection

`currentBreakawayMode()`:
- `IsProcessInJob(NULL)` — lazily bound from `kernel32` because
  `golang.org/x/sys/windows` v0.50 does not export it.
- `QueryInformationJobObject(NULL, JobObjectExtendedLimitInformation, …)` reads
  the current process's job limit flags.
- **Fail-safe**: any detection error → `breakawayBlocked` (never pass a flag
  that could fail the spawn).

### Spawn with fallback

`startDetached(cmd, extraFlags)`:
- base flags = `CREATE_NEW_PROCESS_GROUP | extraFlags`.
- add `CREATE_BREAKAWAY_FROM_JOB` only when mode is `breakawayExplicit`.
- **Defensive retry**: if `Start()` fails with `ERROR_ACCESS_DENIED`/permission
  while the flag was set (policy revoked mid-flight), retry once **without** the
  flag so the child still launches in-job rather than failing outright.

### Scope

All three Windows detached spawns route through `startDetached`:
- `SpawnDaemon` (extra: `DETACHED_PROCESS`) — the critical one; once the daemon
  breaks away, every browser/renderer **it** spawns is already outside the job.
- `SpawnBrowser`, `SpawnDetached` (extra: none) — cover CLI-initiated launches
  (`bxw launch`, `bxw login`) that must outlive the command.

### Safety net (unchanged, complementary)

Where breakaway is impossible (`breakawayBlocked`), the process stays in the job
and dies with it — by design. bxw already recovers via its lazy daemon
relaunch + supervised reconnect path (CHANGELOG R2 / triage §1), so breakaway is
a best-effort durability win layered on top of, not a replacement for, reconnect.

## Non-goals
- No new `JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK` job is created by bxw; we only
  read the ambient policy. Creating our own job to re-parent children is a larger
  change and unnecessary given the reconnect safety net.
- No behavior change on non-Windows platforms.

## Verification
- `go build ./...`, `go vet ./...`.
- `go test ./internal/osport/...` — table-driven tests over every
  `breakawayModeForLimits` branch and the `needsBreakawayFlag` contract.
