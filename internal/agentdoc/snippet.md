<!-- upool:begin -->
## Unity editor access (upool)

This project uses [upool](https://github.com/czy-moyu/upool) so several agents can drive Unity at the same time: every git worktree gets its own Unity editor.

- **Work in your own git worktree, not in the main checkout.** If you are in the main checkout, create one first (`git worktree add ../<name> -b <branch>`) and work from there. The main checkout belongs to the people on the project: depending on its settings, `unity` commands there are refused or go to the editor a person has open, and upool never starts an editor for it.
- **Run `unity` commands from inside your worktree** (`unity command ...`). They reach that worktree's own editor. Do not pass `--port` or `--pid`; they are blocked because ports change whenever editors start.
- **The first command in a worktree starts a headless editor** and may take a few minutes (it copies a warm Library and imports what changed). Just wait for it; never launch Unity yourself.
- **Headless editors render normally.** Enter Play mode with `unity command editor.playmode start`, take screenshots with `unity command "capture game_view" --output-path <file.png> --width 1080 --height 1920`, then look at the image. Leave Play mode with `unity command editor.playmode stop` when you are done.
- **If a command fails with `UPOOL_COMPILE_ERRORS`**, fix the listed errors and run the command again; upool restarts the editor.
- **Tests:** `unity command "test run"` runs them inside your editor. `unity test` (a separate batch run) first stops your editor if it is idle.
- **Save scenes and prefabs you change** (an idle editor may be stopped to free a slot, and it never discards unsaved changes, so unsaved work keeps it alive).
- `upool status` lists all editors; `upool doctor` explains problems.
<!-- upool:end -->
