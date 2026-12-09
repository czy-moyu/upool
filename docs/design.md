# Design notes

Why upool works the way it does, for people changing it.

## The problem

The Unity CLI reaches an editor through the Pipeline package's local server. Each editor picks a free port when it starts, and the CLI finds "the" editor for a project from the working directory or `--project-path`. Several agents sharing one project folder therefore share one editor: Play mode, compilation, the open scene and the Game view are global to it. Agents that copy a `--port` from an earlier run make it worse, because the port belongs to whichever editor started last.

A Unity project folder can only be open in one editor at a time (on Windows the editor holds `Temp/UnityLockfile` exclusively). So "one editor per agent" means "one project folder per agent", and git worktrees are the cheap way to get those.

## Pieces

| Package | Job |
| --- | --- |
| `cmd/upool` | Entry point. Started as `unity`, the binary is the shim; otherwise it is the `upool` CLI (`UPOOL_AS=upool` forces the CLI). |
| `internal/shim` | Parses a `unity` command line, decides whether upool handles it, routes it and retries it. |
| `internal/editor` | Editor lifecycle: start (with seeding), wait until ready, stop, evict, gc, capture warm-up, log scanning. |
| `internal/pool` | The machine-wide registry: which editors upool runs, their state, who is using them. |
| `internal/lock` | Cross-process file lock around the registry (`LockFileEx` / `flock`). |
| `internal/unitycli` | Calls into the real Unity CLI and parses its output. |
| `internal/project` | Finds project roots, reads the editor version, and places a project inside its git repository and worktrees. |
| `internal/seed` | Copies `Library` between worktrees and snapshots (robocopy / `cp -c` / reflinks). |
| `internal/capture` | Detects Unity's cyan placeholder frames in screenshots. |
| `internal/config` | `.upool.json` and the machine settings. |
| `internal/cli` | The `upool` commands, PATH editing, agent instructions. |
| `unity-package` | Optional editor package: synchronous shader compilation and a Play mode frame cap in headless editors. |

## Decisions

**A shim instead of a server.** Agents already call `unity`; any app already passes the working directory to them. A shim that reads the working directory needs no daemon, no per-agent configuration and no cooperation from the app. Everything stateful lives in a small JSON registry guarded by a file lock, so concurrent shim processes coordinate without a coordinator.

**Opt in per project.** Without `.upool.json` the shim is a pure pass-through, so installing it cannot change how other projects behave.

**Readiness comes from the editor.** `unity command "editor status"` answers in about 0.1 s and says whether the editor is compiling, reloading or playing. Process existence alone is not enough: an editor that exists but has no Pipeline server (still loading, compile errors at startup, Safe Mode) must be told apart from one that is ready.

**Reservations before launches.** A shim that decides to launch writes a `starting` entry with its own PID under the lock before it spawns anything. Other shims for the same worktree see the entry and wait instead of launching a second editor. If the launching shim dies, the reservation is pruned because its PID is gone.

**Eviction only takes truly idle editors.** An editor is a candidate when upool started it, no shim is using it, it has been unused for `evictMinIdleSeconds`, and `editor status` says it is ready and not in Play mode. It is then stopped with a normal `editor quit`, which refuses when there are unsaved changes, so unsaved work is never lost to make room. A command that arrives while its editor is being stopped waits for the stop to finish and starts the editor again.

**Detached editors.** Agent hosts often run tools inside a process job that is killed when the tool call ends. Editors are started with `CREATE_BREAKAWAY_FROM_JOB`; when the job forbids breakaway, they are started through WMI (`Win32_Process.Create`), whose parent is the WMI service and outside any job. On Unix they get their own session.

**Seed from the closest commit.** How much of a copied `Library` is reused depends on how much of the code differs, so sources (idle sibling worktrees and snapshots) are ranked by `git diff --name-only` between their commit and the new worktree's. Snapshots are slots under the repository's snapshot folder, each with the branch and commit it was taken at; a new snapshot replaces the closest slot when the two are within `replaceWithinFiles`, and otherwise adds a slot, so a repository with one game mode per branch ends up with one snapshot per mode. Writing and reading a slot hold a per-repository lock.

**Snapshots happen when editors stop.** After an editor upool started quits cleanly, a detached `upool seed --auto` copies its `Library` if the closest snapshot is old or far away. Before reading, it takes a marker under the registry lock, and only if no editor is reserved for the worktree; a launch for that worktree reserves first and then waits while the marker's process lives, so an editor never writes to a `Library` that is being copied.

**Retry only what is safe to retry.** The shim retries a command only when the CLI reports that it could not find an editor (`EDITOR_NOT_RUNNING`) while the editor process is still alive, as happens briefly when entering Play mode or reloading scripts. That error is raised before anything is sent, so the retry cannot run a command twice.

**Screenshots are checked, not trusted.** A freshly opened Game view, and a shader that is still compiling, render as solid cyan. The first screenshot in a headless editor is preceded by a throw-away capture, and any Game view screenshot that contains placeholder cyan is taken again (cyan that stays the same across attempts is assumed to be part of the game).

**No dependencies.** Only the Go standard library, so it builds anywhere Go runs, including networks without access to the module proxy.

## Testing

Unit tests cover parsing, configuration, the registry, locking, worktree detection, log scanning, placeholder detection and file edits. `e2e/` drives real editors on a scratch project (see the README).
