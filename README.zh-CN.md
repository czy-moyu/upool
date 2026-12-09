# upool

**每个 git worktree 一个 Unity 编辑器，并行的 AI agent 不再抢同一个编辑器。**

[English](README.md)

多个 AI 编程 agent 同时开发一个 Unity 项目时，它们都通过 [Unity CLI](https://docs.unity.com/) 和 Pipeline 包驱动同一个编辑器：一个 agent 进入 Play 模式，另一个正在重新编译；截图截到的是别人的场景；写死的 `--port` 把命令发给了碰巧占着这个端口的编辑器。upool 在工具层解决这个问题，不需要改 agent，也不需要改运行 agent 的应用：

- **每个 git worktree 有自己的 Unity 编辑器。** agent 在自己的 worktree 里照常运行 `unity command …`，upool 把命令路由到这个 worktree 的编辑器，第一次使用时自动启动。
- **编辑器以无界面方式运行**（`-batchmode`，使用真实 GPU）：Play 模式、物理、Game 视图截图（包括 Screen Space Overlay UI）都能用，不需要窗口。
- **整机上限**（默认 5 个）控制内存。池满时，会停掉一个闲置且不在 Play 模式的编辑器腾出位置；否则命令排队等待。
- **新 worktree 热启动。** 从闲置的兄弟 worktree 或快照中，挑提交和新 worktree 最接近的那个复制 `Library`，新 worktree 大约 20 秒就能启动，不用重新导入全部资源。快照按分支保存，并会自动更新。
- **主检出目录留给你。** 默认拒绝 agent 在主检出目录使用编辑器，你自己打开的编辑器不会被动到。

upool 适用于任何使用 Unity Pipeline 包（`com.unity.pipeline`）的 Unity 项目，不依赖任何特定的 agent 或应用。

## 工作原理

upool 在 `PATH` 上真正的 Unity CLI 之前装一个小小的 `unity` 垫片（shim）。对于包含 `.upool.json` 的项目，垫片会：

1. 根据当前目录（或 `--project-path`）找到项目，并拒绝 `--port`/`--pid` 定向，因为编辑器每次启动端口都会变；
2. 这个 worktree 没有编辑器在运行时，在整机上限之内启动一个，启动前先准备好 `Library`；
3. 带上 `--project-path` 把命令转给真正的 CLI；编辑器短暂不可达（进入 Play 模式、重载脚本）时自动重试；
4. 检查 Game 视图截图里是否有 Unity 的青色占位画面，有的话重新截。

其他所有命令，以及所有没有 `.upool.json` 的项目，都原样交给真正的 CLI。编辑器以脱离的方式启动，agent 的 shell 和进程作业结束后编辑器仍然存活；闲置超过 `idleTimeoutMinutes` 的会被停掉。

```
agent（worktree a）──┐                        ┌──> worktree a 的无界面编辑器
agent（worktree b）──┼── unity（upool 垫片）──┼──> worktree b 的无界面编辑器
agent（worktree c）──┘           │            └──> worktree c 的无界面编辑器
                                 └── 整机登记表：上限、排队、闲置回收
你（主检出目录）────────────────────────────────> 你自己的编辑器，不受影响
```

## 安装

从 [Releases](https://github.com/czy-moyu/upool/releases) 下载二进制，或者用 Go 1.23+ 编译：

```sh
go install github.com/czy-moyu/upool/cmd/upool@latest
```

然后每台电脑执行一次：

```sh
upool shim install --add-to-path
```

这会把 upool 复制到它自己的 `bin` 文件夹，命名为 `unity` 和 `upool`，并把这个文件夹放到用户 `PATH` 的最前面。**之后请重启运行 agent 的应用**，已经在运行的程序还在用旧的 `PATH`。用 `upool doctor` 检查结果。

## 接入项目

在 Unity 项目目录（包含 `Assets/` 和 `ProjectSettings/` 的文件夹）中：

```sh
upool init                  # 写入 .upool.json 和给 agent 的说明
upool init --with-package   # 同时加入可选的 Unity 包（推荐）
```

把 `.upool.json` 和更新后的 `AGENTS.md`（如果有 `CLAUDE.md` 也一起）提交，让每个 worktree 都有它们。给 agent 的说明会告诉它在自己的 worktree 里工作、怎么截图，以及 upool 的错误是什么意思。

**不想提交任何东西？** 用 `upool init --local`，设置会写到 `.git/upool.json`。仓库的所有分支和所有 worktree 共用这个文件，它不会进入任何提交，切换分支也不会丢。这种方式不写给 agent 的说明，upool 自己的提示信息会告诉 agent 该怎么做。如果同时存在已提交的 `.upool.json`，以 `.upool.json` 为准。

就这些。之后给每个 agent 一个独立的 git worktree（比如一个任务一个 worktree），让它在里面运行 `unity` 命令：

```sh
git worktree add ../game-task-42 -b task-42
cd ../game-task-42
unity command "editor status"        # 第一次使用时启动这个 worktree 的编辑器
unity command editor.playmode start
unity command "capture game_view" --output-path shot.png --width 1080 --height 1920
```

如果应用为每个对话创建一个 worktree（例如 `<repo>/.cindy-worktrees/<name>`），不需要额外设置：每个对话的命令都会到达它自己的编辑器。

## 命令

| 命令 | 作用 |
| --- | --- |
| `upool init [path]` | 让项目接入：`.upool.json`、agent 说明，可选 Unity 包 |
| `upool status [--all] [--json]` | 列出编辑器：状态、Play 模式、PID、内存、闲置时间 |
| `upool up [path] [--gui]` | 启动（或等待）某个 worktree 的编辑器；`--gui` 带窗口打开 |
| `upool down [path] [--save\|--discard] [--force]` | 停止某个 worktree 的编辑器；`--all` 停止所有 upool 启动的编辑器 |
| `upool restart [path]` | 停止后重新启动 |
| `upool log [path] [--errors] [-n N]` | 查看编辑器日志的末尾，或只看编译错误 |
| `upool gc [--all]` | 停止超过 `idleTimeoutMinutes` 未使用的编辑器（每隔几分钟也会自动运行） |
| `upool seed [path] [--from DIR] [--info]` | 把一个已关闭 worktree 的 `Library` 存为快照，供新 worktree 使用；`--info` 列出快照，以及新 worktree 会从哪里复制 |
| `upool doctor [path]` | 检查安装和项目，并解释问题 |
| `upool config list\|get\|set` | 整机设置 |
| `upool shim install\|uninstall\|status` | 管理 `unity` 垫片 |

`[path]` 默认是当前目录。

## 配置

### 项目：`.upool.json`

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

| 键 | 含义 |
| --- | --- |
| `mainWorktree` | `deny`（默认）：拒绝在主检出目录运行 `unity` 命令，因为那是你工作的地方。`warn`：允许但给出警告。`allow`：允许。upool 从不在主检出目录启动编辑器；临时放行一次可设置 `UPOOL_ALLOW_MAIN=1`。 |
| `autoStart` | worktree 的第一条命令自动启动它的编辑器。 |
| `editorMode` | `headless`（带 GPU 的批处理模式）或 `gui`。 |
| `targetFps` | 无界面编辑器中 Play 模式的帧率上限，游戏自己没设置时生效（需要 Unity 包）。不设的话 Play 模式会全速运行。`0` 表示不管。 |
| `captureWarmup` | 无界面编辑器第一次截图前先截一张丢弃；截图出现青色占位画面时重新截。 |
| `seed.sources` | 新 worktree 的 `Library` 可以来自哪里：`worktrees`（闲置的兄弟 worktree）和 `snapshot`（快照）。和新 worktree 的提交相差文件最少的来源优先；相同时按这里的顺序。 |
| `seed.exclude` | 不复制的 `Library` 顶层条目。 |
| `seed.autoSnapshotHours` | upool 启动的编辑器正常停止后，如果最接近的快照已超过这么多小时，或者没有接近的快照（另一个分支），就在后台保存它的 `Library`。默认 6；`0` 关闭自动快照。 |
| `seed.maxSnapshots` | 每个仓库最多保留的快照数，默认 6，超出时删除最久没用的。每份大约和一个 `Library` 文件夹一样大。 |
| `seed.replaceWithinFiles` | 新快照和最接近的已有快照相差不超过这么多文件（默认 1000）时替换它，否则另存一份。 |
| `editorArgs` | 额外的编辑器命令行参数。 |
| `readyTimeoutSeconds` | 等待编辑器就绪的最长时间（首次导入可能比较久）。 |

### 整机：`upool config`

| 键 | 默认 | 含义 |
| --- | --- | --- |
| `maxEditors` | 5 | upool 同时运行的编辑器数量，跨所有项目。你自己打开的编辑器不计入。 |
| `idleTimeoutMinutes` | 30 | `gc` 停止闲置这么久的编辑器。 |
| `evictMinIdleSeconds` | 60 | 池满时，闲置至少这么久（且不在 Play 模式、没有未保存修改）的编辑器可以被停掉腾位置。 |
| `queueTimeoutMinutes` | 30 | 命令等待空位的最长时间。 |
| `unityPath` | | 真正的 Unity CLI 路径，`PATH` 上找不到时使用。 |
| `spawn` | `auto` | Windows：编辑器的启动方式（`direct`、`wmi`，或 `auto` = 先 direct 再 WMI）。 |

状态保存在 Windows 的 `%LOCALAPPDATA%\upool`，其他系统的 `~/.upool`（可用 `UPOOL_HOME` 覆盖）：设置、编辑器登记表、编辑器日志、`Library` 快照和垫片。

环境变量覆盖：`UPOOL_MAX_EDITORS`、`UPOOL_EVICT_MIN_IDLE`、`UPOOL_UNITY`、`UPOOL_SPAWN`、`UPOOL_ALLOW_MAIN`。

## agent 会看到的错误

错误使用 Unity CLI 自己的格式返回：带 `--format json` 时在 stdout 输出 JSON 信封，否则在 stderr 输出文字。

| 代码 | 含义 |
| --- | --- |
| `UPOOL_MAIN_WORKTREE` | 在主检出目录运行了命令；请在 worktree 中工作。 |
| `UPOOL_PORT_BLOCKED` | 使用了 `--port`/`--pid`；请改为在 worktree 目录中运行。 |
| `UPOOL_COMPILE_ERRORS` | 脚本无法编译，编辑器无法启动。会列出错误；修好后重新运行命令。 |
| `UPOOL_EDITOR_START_FAILED` | 编辑器启动过程中退出；附带日志末尾。 |
| `UPOOL_QUEUE_TIMEOUT` | 规定时间内没有空出编辑器位置。 |
| `UPOOL_PROJECT_IN_USE` | 另一个编辑器打开了这个项目，且它的 Pipeline 没有响应。 |
| `UPOOL_EDITOR_BUSY` | `unity test` 需要项目处于关闭状态，但它的编辑器正忙；请改用 `unity command "test run"`。 |
| `UPOOL_STOP_REFUSED` | 编辑器有未保存的修改或处于 Play 模式；使用 `--save`、`--discard` 或 `--force`。 |

## Unity 包

可选包 `io.github.czy-moyu.upool`（位于 [`unity-package/`](unity-package)）只在 upool 以无界面方式启动的编辑器中起作用：

- 同步编译着色器，避免着色器编译期间截图出现青色占位画面；
- 游戏自己没设置帧率时，把 Play 模式帧率限制在 `targetFps`，而不是每秒跑几百帧。

用 `upool init --with-package` 加入，或者自己加到 `Packages/manifest.json`：

```json
"io.github.czy-moyu.upool": "https://github.com/czy-moyu/upool.git?path=/unity-package"
```

## 快照和分支

分支之间差别很大时（比如每个分支一种玩法），从别的分支复制来的 `Library` 省不了多少时间。所以 upool 为每个仓库保留多份快照，一般每个长期分支一份，新 worktree 复制提交和自己最接近的那份：

- 在已关闭的 worktree（或者关掉编辑器后的主检出目录）运行 `upool seed`，保存它的 `Library`：同一分支的快照会被更新，新分支会多存一份。
- upool 启动的编辑器正常停止时（闲置超时、`upool down`、腾位置），会自动做同样的事，每份快照最多每 `autoSnapshotHours` 小时更新一次。复制在后台进行；这期间要为这个 worktree 启动编辑器会先等它完成。记录在 upool 文件夹的 `logs/snapshots.log`。
- `upool seed --info` 列出快照，并按相差文件数排出新 worktree 会从哪里复制。

## 注意事项

- **内存。** 小项目的无界面编辑器连同导入进程大约占 1 GB，大项目会占好几 GB。请按内存大小设置 `maxEditors`。
- **未保存的修改会让编辑器保持运行。** upool 不会自作主张丢弃它们：腾位置时会跳过有未保存场景或预制体的编辑器。agent 应该保存自己改过的内容。
- **编译错误。** 脚本无法编译时，无界面编辑器无法启动；agent 会收到错误并修复。已经在运行的编辑器遇到编译错误会继续运行。
- **`unity test`** 会启动一个独立的批处理编辑器，所以 upool 会先停掉这个 worktree 的闲置编辑器。在编辑器内跑测试（`unity command "test run"`）可以避免重启。
- **GUI 模式**（`upool up --gui` 或 `editorMode: gui`）会为某个 worktree 打开一个正常的带窗口编辑器，方便你观察。

## 平台支持

已在 Windows 11 + Unity 6000.3 + Unity CLI 1.0.1 上完成端到端测试。macOS 和 Linux 的代码在 CI 中能编译并通过单元测试，但还没有在真实编辑器上运行过，欢迎反馈。

## 开发

```sh
go test ./...                                   # 单元测试
UPOOL_E2E_UNITY=6000.3.16f1 go test -tags e2e -v -timeout 60m ./e2e   # 真实编辑器
```

端到端测试会在临时文件夹中创建一个带 git worktree 的 Unity 临时项目（使用独立的 `UPOOL_HOME`），检查按需启动、Library 预热、Play 模式、帧率上限、截图、并行调用、排队与回收、带未保存修改时的停止、编译错误，以及编辑器能否在 agent 的进程作业结束后存活。它不会改动你的 `PATH` 或你的项目。

upool 除 Go 标准库外没有任何依赖。

## 许可证

[MIT](LICENSE)
