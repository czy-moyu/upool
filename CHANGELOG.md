# Changelog

## 0.1.0 (2026-12-09)

First version.

- `unity` shim that routes commands to a per-worktree editor, starts it on demand and retries across Play mode and script reloads.
- Machine-wide editor cap with a queue and eviction of idle editors.
- `Library` seeding from idle sibling worktrees or snapshots, choosing the source whose commit is closest.
- Several snapshots per repository (typically one per branch), refreshed automatically when editors upool started stop cleanly.
- Headless editors started outside the agent's process job (Windows: breakaway, then WMI).
- Detection of placeholder frames in Game view screenshots.
- `upool` commands: init, status, up, down, restart, log, gc, seed, doctor, config, shim.
- `upool init --local`: settings in `.git/upool.json`, shared by every branch and worktree without a commit.
- Optional Unity package: synchronous shader compilation and Play mode frame cap in headless editors.
