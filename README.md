# upool

**One Unity editor per git worktree, so parallel AI agents stop fighting over one editor.**

[中文说明](README.zh-CN.md)

When several AI coding agents work on one Unity project at the same time, they all drive the same editor through the [Unity CLI](https://docs.unity.com/) and its Pipeline package: one agent enters Play mode while another recompiles, screenshots show someone else's scene, and a hard-coded `--port` sends commands to whichever editor happens to own it. upool fixes this at the tool level, without changing the agents or the app that runs them:

- **Every git worktree gets its own Unity editor.** An agent working in its worktree simply runs `unity command …`; upool routes the call to that worktree's editor and starts one on first use.
- **Editors run headless** (`-batchmode` with a real GPU): Play mode, physics and Game view screenshots, Screen Space Overlay UI included, all work without a window.
- **A machine-wide cap** (default 5) keeps memory in check. When the pool is full, an editor that has been idle and outside Play mode is stopped to make room; otherwise the call waits in line.
- **New worktrees start warm.** The `Library` folder is copied from whichever idle sibling worktree or snapshot is closest to the new worktree's commit, so a fresh worktree starts in about 20 seconds instead of reimporting everything. Snapshots are kept per branch and refreshed automatically.
- **The main checkout stays yours.** Agents are refused there by default; your own editor is never touched.

upool works with any Unity project that uses the Unity Pipeline package (`com.unity.pipeline`). It has no runtime dependency on any particular agent or app.

## How it works

upool installs a small `unity` shim ahead of the real Unity CLI on `PATH`. For projects that contain a `.upool.json`, the shim:

1. finds the project from the working directory (or `--project-path`) and refuses `--port`/`--pid` targeting, because ports change whenever editors start;
2. starts that worktree's editor if none is running, within the machine-wide cap, seeding `Library` first;
3. forwards the command to the real CLI with `--project-path`, and retries it when the editor was briefly unreachable (entering Play mode, reloading scripts);
4. checks Game view screenshots for Unity's cyan placeholder frames and captures again when it finds one.

Every other command, and every project without `.upool.json`, passes straight through to the real CLI. Editors are started detached, so they survive the agent's shell and process job; idle ones are stopped after `idleTimeoutMinutes`.

```
agent (worktree a) ──┐                       ┌──> headless editor for worktree a
agent (worktree b) ──┼── unity (upool shim) ─┼──> headless editor for worktree b
agent (worktree c) ──┘          │            └──> headless editor for worktree c
                                └── machine-wide registry: cap, queue, idle eviction
you (main checkout) ─────────────────────────────> your own editor, untouched
```

## Install

Download a binary from [Releases](https://github.com/czy-moyu/upool/releases), or build it with Go 1.23+:

```sh
go install github.com/czy-moyu/upool/cmd/upool@latest
```

Then, once per computer:

```sh
upool shim install --add-to-path
```

This copies upool into its own `bin` folder as `unity` and `upool`, and puts that folder first on your user `PATH`. **Restart the app that runs your agents afterwards**, since programs that are already running keep their old `PATH`. Check the result with `upool doctor`.

## Set up a project

In the Unity project (the folder with `Assets/` and `ProjectSettings/`):

```sh
upool init                  # writes .upool.json and the agent instructions
upool init --with-package   # also adds the optional Unity package (recommended)
```

Commit `.upool.json` and the updated `AGENTS.md` (and `CLAUDE.md`, if you have one) so every worktree has them. The agent instructions tell agents to work in their own worktree, how to take screenshots, and what upool's errors mean.

**Not committing anything?** `upool init --local` writes the settings to `.git/upool.json` instead. Every branch and every worktree of the repository shares that file, it is never part of a commit, and switching branches does not remove it. Agent instructions are skipped in this mode; upool's own messages tell agents what to do. A committed `.upool.json` takes precedence over `.git/upool.json`.

That is all. Now give each agent its own git worktree, for example one task per worktree, and let it run `unity` commands from there:

```sh
git worktree add ../game-task-42 -b task-42
cd ../game-task-42
unity command "editor status"        # starts this worktree's editor on first use
unity command editor.playmode start
unity command "capture game_view" --output-path shot.png --width 1080 --height 1920
```

Apps that create a worktree per conversation (for example under `<repo>/.cindy-worktrees/<name>`) need no further setup: each conversation's commands reach its own editor.

## Commands

| Command | What it does |
| --- | --- |
| `upool init [path]` | Opt a project in: `.upool.json`, agent instructions, optionally the Unity package |
| `upool status [--all] [--json]` | List editors: state, Play mode, PID, memory, idle time |
| `upool up [path] [--gui]` | Start (or wait for) a worktree's editor; `--gui` opens it with a window |
| `upool down [path] [--save\|--discard] [--force]` | Stop a worktree's editor; `--all` stops every editor upool started |
| `upool restart [path]` | Stop and start again |
| `upool log [path] [--errors] [-n N]` | Show the end of an editor's log, or just its compile errors |
| `upool gc [--all]` | Stop editors unused for `idleTimeoutMinutes` (also runs on its own every few minutes) |
| `upool seed [path] [--from DIR] [--info]` | Save a closed worktree's `Library` as a snapshot for new worktrees; `--info` lists snapshots and what a new worktree would copy |
| `upool doctor [path]` | Check the installation and a project, and explain problems |
| `upool config list\|get\|set` | Machine settings |
| `upool shim install\|uninstall\|status` | Manage the `unity` shim |

`[path]` defaults to the current directory.

## Configuration

### Project: `.upool.json`

```json
{
  "version": 1,
  "mainWorktree": "deny",
  "autoStart": true,
  "editorMode": "headless",
  "targetFps": 60,
  "captureWarmup": true,
  "seed": { "sources": ["worktrees", "snapshot"], "exclude": ["Bee", "BuildCache", "PlayerDataCache", "EditorInstance.json"], "autoSnapshotHours": 6, "maxSnapshots": 6 },
  "readyTimeoutSeconds": 1800
}
```

| Key | Meaning |
| --- | --- |
| `mainWorktree` | `deny` (default): `unity` commands in the main checkout are refused, since that is where you work. `warn`: allowed with a warning. `allow`: allowed. upool never starts an editor there; set `UPOOL_ALLOW_MAIN=1` to override once. |
| `autoStart` | Start a worktree's editor on its first command. |
| `editorMode` | `headless` (batch mode with GPU) or `gui`. |
| `targetFps` | Play mode frame-rate cap in headless editors, applied when the game sets none (needs the Unity package). Without it, Play mode runs as fast as it can. `0` leaves it alone. |
| `captureWarmup` | Before the first screenshot in a headless editor, take a throw-away one, and capture again when a screenshot shows placeholder cyan. |
| `seed.sources` | Where a new worktree's `Library` may come from: `worktrees` (an idle sibling) and `snapshot`. The source whose commit differs from the new worktree's in the fewest files wins; this order breaks ties. |
| `seed.exclude` | Top-level `Library` entries that are not copied. |
| `seed.autoSnapshotHours` | When an editor upool started stops cleanly, its `Library` is saved in the background if the closest snapshot is older than this many hours, or if no snapshot is close (another branch). Default 6; `0` turns automatic snapshots off. |
| `seed.maxSnapshots` | Snapshots kept per repository, default 6; the least recently used go first. Each is about the size of a `Library` folder. |
| `seed.replaceWithinFiles` | A new snapshot replaces the closest existing one when their commits differ in at most this many files (default 1000); otherwise it is kept beside it. |
| `editorArgs` | Extra editor command-line arguments. |
| `readyTimeoutSeconds` | How long to wait for an editor to become ready (a first import can take a while). |

### Machine: `upool config`

| Key | Default | Meaning |
| --- | --- | --- |
| `maxEditors` | 5 | Editors upool runs at the same time, across all projects. Editors you open yourself do not count. |
| `idleTimeoutMinutes` | 30 | `gc` stops editors unused this long. |
| `evictMinIdleSeconds` | 60 | When the pool is full, an editor idle at least this long (and outside Play mode, with no unsaved changes) may be stopped to make room. |
| `queueTimeoutMinutes` | 30 | How long a command waits for a free slot. |
| `unityPath` | | The real Unity CLI, if it cannot be found on `PATH`. |
| `spawn` | `auto` | Windows: how editors are started (`direct`, `wmi`, or `auto` = direct, then WMI). |

State lives in `%LOCALAPPDATA%\upool` on Windows and `~/.upool` elsewhere (`UPOOL_HOME` overrides it): settings, the editor registry, editor logs, `Library` snapshots and the shim.

Environment overrides: `UPOOL_MAX_EDITORS`, `UPOOL_EVICT_MIN_IDLE`, `UPOOL_UNITY`, `UPOOL_SPAWN`, `UPOOL_ALLOW_MAIN`.

## Errors agents see

Errors come back in the Unity CLI's own format: a JSON envelope on stdout with `--format json`, text on stderr otherwise.

| Code | Meaning |
| --- | --- |
| `UPOOL_MAIN_WORKTREE` | Command run in the main checkout; work in a worktree. |
| `UPOOL_PORT_BLOCKED` | `--port`/`--pid` used; run from the worktree instead. |
| `UPOOL_COMPILE_ERRORS` | The editor could not start because scripts do not compile. The errors are listed; fix them and run the command again. |
| `UPOOL_EDITOR_START_FAILED` | The editor exited during startup; the log tail is included. |
| `UPOOL_QUEUE_TIMEOUT` | No editor slot became free in time. |
| `UPOOL_PROJECT_IN_USE` | Another editor has the project open and its Pipeline does not answer. |
| `UPOOL_EDITOR_BUSY` | `unity test` needs the project closed, but its editor is busy; run `unity command "test run"` instead. |
| `UPOOL_STOP_REFUSED` | An editor has unsaved changes or is in Play mode; use `--save`, `--discard` or `--force`. |

## Unity package

The optional package `io.github.czy-moyu.upool` (in [`unity-package/`](unity-package)) only acts in editors upool starts headless:

- it compiles shaders synchronously, so screenshots do not show cyan placeholders while a shader compiles;
- it caps the Play mode frame rate at `targetFps` when the game sets none, instead of letting it spin at hundreds of frames per second.

`upool init --with-package` adds it, or add it to `Packages/manifest.json` yourself:

```json
"io.github.czy-moyu.upool": "https://github.com/czy-moyu/upool.git?path=/unity-package"
```

## Snapshots and branches

When branches differ a lot (say, one game mode per branch), a `Library` from another branch saves little. upool therefore keeps several snapshots per repository, usually one per long-lived branch, and a new worktree copies the one whose commit is closest to its own:

- `upool seed` in a closed worktree (or the main checkout, with your editor closed) saves its `Library`. It refreshes the snapshot of the same branch, or adds one for a new branch.
- Editors upool started do the same on their own when they stop cleanly (idle timeout, `upool down`, making room), at most every `autoSnapshotHours` per snapshot. The copy runs in the background; an editor starting for that worktree meanwhile waits for it. See `logs/snapshots.log` in upool's folder.
- `upool seed --info` lists the snapshots and ranks what a new worktree would copy, with the number of files that differ.

## Good to know

- **Memory.** A headless editor of a small project uses about 1 GB including its import workers; a large project uses several. Size `maxEditors` to your RAM.
- **Unsaved changes keep an editor alive.** upool never discards them on its own: an editor with unsaved scenes or prefabs is skipped when freeing slots. Agents should save what they change.
- **Compile errors.** A headless editor cannot start while scripts do not compile; agents get the errors and fix them. An editor that is already running keeps running through compile errors.
- **`unity test`** launches a separate batch editor, so upool stops the worktree's idle editor first. Running tests inside the editor (`unity command "test run"`) avoids the restart.
- **GUI mode** (`upool up --gui`, or `editorMode: gui`) opens a normal editor window for a worktree, for when you want to watch.

## Platform support

Tested end to end on Windows 11 with Unity 6000.3 and Unity CLI 1.0.1. The macOS and Linux code paths build and pass unit tests in CI but have not been run against real editors yet; reports are welcome.

## Development

```sh
go test ./...                                   # unit tests
UPOOL_E2E_UNITY=6000.3.16f1 go test -tags e2e -v -timeout 60m ./e2e   # real editors
```

The end-to-end test creates a scratch Unity project with git worktrees in a temporary folder (with its own `UPOOL_HOME`) and checks lazy start, seeding, Play mode, the frame cap, screenshots, parallel calls, the queue and eviction, stopping with unsaved changes, compile errors, and that editors outlive the agent's process job. It does not touch your `PATH` or your projects.

upool has no dependencies outside the Go standard library.

## License

[MIT](LICENSE)
