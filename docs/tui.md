# Terminal UI

Running `bam` alone on a terminal opens a k9s-style table of every plan (or the live board, once you have pinned pipelines; see "The board"), with a plan screen behind it to browse detail, watch a build live, read its logs, run a preset, and cancel. The README and the [tour](tour.md) show the daily use; this page has the whole key list and the details.

`bam ui` opens it explicitly. To keep the UI out of the way, use `--no-tui`, set `BAM_NO_TUI=1`, or pipe bam's output. On a pipe, on a dumb terminal, or without a terminal, bare `bam` prints help.

Terminals under 20 rows or 60 columns keep a one-line header.

## The board

`bam top` on a terminal, and `:top` in the UI, open a live board of the server: a **Needs you** list, the **Agents** (the busy share of the online, enabled agents as a bar and four counts, `N building · N idle · N down · N disabled`, plus every agent that is offline or disabled), and your **Pinned** pipelines by group (each group under a ruled heading made from its name, `integration` as `Integration` and `release-train` as `Release train`, with the number of pipelines and how many fail and run at the right, and under each pipeline one muted line with its pass record: how many of the results read passed, the current run of failures or passes with its first day, and the last pass; bam reads nothing more for it), a plan pin shown by its plan's name (cut at its end to fit) and a preset by the preset's name, with their last 10 results, the build running now and its time against the usual one. Each column of a pin's row starts at the same place on every row and keeps two spaces from the next; when the panel is too narrow, the stage, then the progress bar, then the run time give way before the name is cut. Pin pipelines with `bam pin add` or the `monitor:` setting (see [configuration](configuration.md)). Bare `bam` opens the board once any pipeline is pinned; with no pins it opens the plan table, and `:plans` always does.

With `agents:` set (see [configuration](configuration.md#your-agents-agents)) the Agents panel becomes **Your agents**: the four counts (building, idle, down, disabled), one row per pool of agents whose names differ only in their last number, with one mark for each agent in number order (`●` building, `○` idle, `⊘` disabled, `✗` down), the names of the agents that are down or disabled, and a row for each name start no agent matches. It is a tab stop: `j` and `k` move over the pools, which scroll when they outnumber the panel's lines, and `enter` on a pool lists its agents with what each builds.

**What each agent builds.** From 160 columns and 40 rows, under each pool's line every building agent has a row: its number in the pool, the job it runs (`PROJ-PLAN-JOB1-44`), its plan and branch, the pin group the build belongs to (`Integration`, in colour) and how long it has run. The idle agents of a pool are named on one line under its rows (`idle  5 6 7`). An agent running a deployment shows `deploying`, the deployment project, environment and release, and how long it has run. The cursor moves over the rows, and `enter`, `l`, `t`, `i`, `o`, `y` and `P` act on the build the agent runs (`P` asks for a group and pins its plan); on a deployment only `o` and `y` act, on the deployment's page in Bamboo. A smaller terminal keeps one line a pool, and `enter` on it lists the same rows. bam reads the list behind Bamboo's Build activity page, which names the agent of each running job and deployment from the moment it starts, on every read of the board, and reads each new build once while it runs for its plan, branch, start and pin group. The list is not part of Bamboo's documented REST API: a Bamboo that refuses it gets the older lookup, and one dim line under the pools says deployments are not shown. The older lookup lists the running builds, reads the first lines of each running job's log once, which name its agent, and matches them to your busy agents; it finds no deployment. A build bam could not match shows `building · build not found`. In the older lookup builds on plan branches come from the plan list and main plans from the result list; when this Bamboo has no such list, or it takes more than 20 seconds, one dim line under the pools says which builds are not shown. The read is made only while one of your agents is busy, and `bam agent show NAME` finds a branch build the same way. Needs you raises each of your agents that is down or disabled, and no other team's. While it is set, the board reads agent details for your agents only. `a` shows every agent of the server, as `bam top --all` does, and again to come back. With no `agents:` set, the Agents panel stays as it was and adds one line saying how to list yours.

The board refreshes by itself, with no key pressed, and never stops for idleness (Home does after 10 idle minutes). Agents and the pinned builds are read every 15 seconds; every minute the read is in full, which also learns each pin's plan and usual build time again. What each building agent runs is read every 15 seconds too; with the older lookup it is looked up once a minute and the 15-second read keeps the last lookup. The header says how old the data is. When a read gets nothing, the old data stays and the header says `stale` until a read works. The two small charts, the busy share and the length of the server's queue, each print the lowest and highest value they have drawn since the board opened and are not saved.

`enter` opens the selected pipeline, or the selected build, in the plan screen; `l`, `t`, `i`, `o` and `y` work as elsewhere, on a pin's running build or else its newest result, or on the build a building agent runs. `esc` comes back to the board. `tab` moves between Needs you, Your agents (when `agents:` is set) and Pinned. A pin that started other pipelines shows them as a tree under its row, as `bam build tree` prints them (every pipeline and every stage, with the stage a running or failed pipeline is in, such as `3/5 Run integration builds`): the tree of the build running now, else of the newest one. `space` folds or unfolds the selected pin's tree until bam exits, `j` and `k` move over its pipelines, `enter` opens one, and `t`, `o`, `y` and `l` work on it as on a pin. When Pinned is too short for every tree, trees that are finished and all succeeded fold to one line first, then the longest tree is cut and ends in `+N more · t opens the tree`. A failed child pipeline adds a Needs you line naming the pin and the child. bam reads a tree in full once per build of the pin; a running tree refreshes with the full refresh every minute and reads only the pipelines and jobs that run, and lists the plans again when the pin's build ends and every 5 minutes while a child runs. `bam top --once --tree` prints the trees under the pins. `P` unpins the selected pipeline, or, on a building agent's row, asks for a group and pins that build's plan. No key changes anything on Bamboo; `P` writes only bam's settings file, and a pin that lives in `.bam.yaml` is edited there by hand.

The bell rings once when a new line joins Needs you (not when a line only changes its numbers); `bell: false` turns it off. Under 20 rows or 60 columns the board shows its header and Needs you only.

**A pin follows its branches.** A pin written as a plan key without a branch shows the plan's own line, then one line per plan branch that built in the last 7 days, newest first, indented under it, at most 10, then `+N more branches`. A branch line has a pin's columns, the cursor walks over it, `enter`, `o` and `y` act on it, and Needs you raises a failed branch or one running half again past its usual time. A pin written with a branch (`PLAN@branch`) or a preset shows no branches. The full read every minute lists the plan's branches and reads each one's builds, one request per branch; the 15-second read asks again only for the branches already listed, so a branch that builds for the first time shows on the next full read.

**There is no queue panel.** The queue is a long list of builds that mostly are not yours, so the board counts it (the second chart) and says nothing more of it, except for the pipelines you pinned: Needs you raises a build of a pinned pipeline that has waited over 5 minutes for an agent, for example `PROJ-BUILD-483 has waited 12m for an agent`. `bam queue` still lists the queue with the time each build waited and why it waits. A wait of 48 hours or more reads as days and hours, `57d 4h`.

From 40 rows of height the board gives each panel room: an empty row under its title and above its bottom border, and two empty columns between its border and its text. The Agents panel takes the rows its lines need (one line a pool and a row for each building agent). **Needs you** shows every line it has until it fills a third of the rest, then scrolls, and its title counts them (`Needs you · 13 of 25`). In one column Needs you takes its lines up to a third of the rest and Pinned takes what is left, never less than a third. From 160 columns of width the board uses two columns: Needs you and Agents stacked on the left (45% of the width), and Pinned the full height on the right. On the left Needs you and Agents share the column: each shows every line it has when both fit, splitting the spare rows evenly, and when they do not, each gets half and a panel that needs less gives the rest to the other. The Agents panel there lists every agent that is offline or disabled while they fit, then ends in `… and N more offline or disabled`. Pinned keeps an empty row between two groups while every pin still fits. Below 40 rows the board lays out tightly, as before. `bam top --once`, `--json` and a pipe print the board once instead.

## Projects

`:projects` (or `:proj`) lists the projects, `(all)` first, `●` on the one the plans are narrowed to. `enter` shows that project's plans; `esc` goes back to the list. A configured project the server does not have is marked `missing`.

To open the UI on one project, pass `bam --project BAMCI` (or `bam ui --project BAMCI`), or set `default_project: BAMCI` in `.bam.yaml`, under a server in the machine file, or under a `repos` entry. `--project all` opens on every project.

## Nothing changes by accident

No lowercase key changes anything on the server. `R` only opens the run form, `ctrl-R` inside that form is the only key that starts a build, and `C` always asks before it cancels one.

Leaving the UI never stops a build: quitting, leaving a screen and switching server all cancel *watches*, and a watch is not a build. Only `C` in the UI, and `bam build cancel` on the command line, stop a build.

## Plan screen

`enter` on a plan opens its plan screen: the plan's full name on top, its builds on the left, and on the right the stages of the selected build and the plans that build triggered. `enter` on a triggered plan opens its own plan screen; `esc` comes back.

## Run sets

`:sets` lists the run sets with their last run. `enter` opens a set: its stages and runs, live while it runs. `R` runs it (a prompt takes optional variables, `d` previews the dry run, `ctrl-R` starts it), `U` resumes an interrupted run, or one shown as abandoned because its bam is gone (a closed terminal or a crash), `F` reruns the failed runs; resume and rerun ask again for the variables the run was started with. The train keeps running while you browse, one per window; `q` asks first and leaves it interrupted, to continue with `U` or `bam set resume`. Quitting while Bamboo has not yet answered a run or rerun waits up to 10 seconds for the answer and prints it; `q` or `ctrl-c` again quits at once. If a trigger's answer was never recorded, `U` asks which build is the run's before it starts anything. A set run by another bam is shown and re-read every few seconds.

`H` on a set, in the sets table or on the set screen, lists its past runs, newest first, as `bam set history` does. `esc` closes it.

## Repositories in the run form

A preset with `repositories` shows one read-only row per entry in the run form, after the variables: the repository name on the left, the branch it must build on the right. To change a repository's branch, edit the preset or pass `--repository` to `bam run`.

When you press `ctrl-R`, bam reads the plan branch's newest finished job. If every repository already builds the wanted branch, the build starts. Otherwise a dialog shows the differences and the Repositories tab link; change the branches in your browser, then confirm to start the build. bam never saves the tab.

The presets table shows the repository branch in its BRANCH column, such as `repo-a=feature/PROJ-101 +1`.

## Plan stats

`:stats` shows the success rate, durations, the wait for an agent, the slowest stages and jobs, and failing jobs over the last 20 builds of the plan or preset under the cursor, as `bam plan stats` does; `:stats PROJ-BUILD` or `:stats provision` names one. `esc` closes it.

## Build trees

`t` on a build, or `:tree KEY` from the command bar, opens its tree: the build and every build it triggered, with their stages, live while they run. `enter` opens the selected build and `l` its logs, `esc` comes back. `F` lists the failed builds whose parents succeeded and asks before rerunning them, then keeps watching the tree.

A tree you have seen before draws at once, also after you restart bam.
It says `refreshing…` while bam reads it again, or `refresh failed` when Bamboo does not answer.
`r` reads the whole tree again.
bam keeps trees for 7 days in `$XDG_CACHE_HOME/bam/tree/` (`~/.cache/bam/tree/` by default); you can delete that folder at any time.

## Mouse

A left click selects the row under the pointer and focuses its panel, on Home's tables, the plan screen's Builds, Stages and Tree, and the board's panels. On the board, the names and build numbers in Pinned are underlined: a plain click on a pin's name, or on a child pipeline's plan name, opens that plan's page in Bamboo, and a click on a build number (`#691`, or the number of a child's build key) opens that build's page. bam opens the page itself through the same opener as `o`, and writes no terminal link into the board, so a terminal that opens links on a click cannot open it a second time; a click anywhere else on the line, or on a Needs you or Agents line, only selects it, as every other click does: `enter` and `o` still open. The wheel scrolls the panel under the pointer, three rows a notch (on the board it moves the panel's cursor), and scrolls the log screen. The wheel also scrolls the help and stats overlays while the pointer is over them. Prompts, other overlays and the other screens ignore the mouse. The UI takes the mouse from your terminal, so select text with `shift` held (`option` in some macOS terminals).

## Keys

| | Keys | Does |
| --- | --- | --- |
| Move | `j` `k` `↑` `↓` | up / down in the focused panel |
| | `g` `G` | first / last row |
| | `tab` | next panel: Builds, Stages, Tree |
| | `shift-tab` | previous panel |
| | `1` `2` `3` | focus Builds, Stages, Tree (on Home: open the plan screen there) |
| | `enter` | drill in: a build's stages, expand a stage, open a triggered plan |
| | `esc` | back one level, close an overlay; from Stages or Tree to Builds; from a triggered plan to its parent; from Builds to the screen the plan was opened from (Home, the board, a set, a tree); from a project's plans to `:projects` |
| Home | `enter` | open the plan screen; on a preset, show what it sends |
| | `E` | edit the selected preset's file |
| | `D` | remove the selected preset (asks first) |
| | `s` | next sort column |
| | `:` | command bar: :plans :presets :sets :projects :tree :stats :top :project :server :sort :q |
| | `m` | pin the selected plan to `bam top` (asks for the group); also on a plan's screen |
| Board | `tab` | next panel: Needs you, Your agents (when `agents:` is set), Pinned |
| | Needs you, Agents, Pinned | one sentence each in the help overlay: what the panel lists |
| | `a` | your agents and Needs you only, or the whole server; `enter` on a pool lists its agents and what they build |
| | `enter` | open the selected pipeline or build; `esc` comes back to the board |
| | `P` | unpin the selected pipeline, or pin the plan of the build the selected agent runs (asks for the group) |
| View | `l` | logs for the selection: a stage, a job, or failed jobs; a running build: its current stage, live |
| | `a` | all logs, not only failed; in the run form or set vars prompt, add a variable |
| | `f` | follow the jobs on the log screen |
| | `w` | wrap long log lines; again to cut them |
| | `E` | open the whole log in your pager |
| | `/` | filter the focused list, or search the log |
| | `n` `N` | next / previous match, or next failure with no search |
| | `r` | refresh the focused panel |
| | `t` | the build tree of the selected build: every build it triggered |
| | `i` | why the open build failed: each failed job's error lines and the likely cause, like `bam build investigate` (plan screen) |
| | `e` | expand the current error |
| | `H` | past runs of the set (sets table, set screen) |
| Run | `R` | open the run form for the selection |
| | `ctrl-R` | run (in the form); checks the preset's repositories first |
| | `d` | dry-run: show what would be sent, and the repository branches it checks (in the form) |
| | `space` | cycle an options field (in the form); on the board, fold or unfold a pin's child pipelines |
| | `f` | use the build's revision (in the form, on the revision row) |
| | `C` | cancel the selected build (asks first) |
| | `p` | save the selected build's variables as a preset (asks for a name) |
| | `U` | resume the set's interrupted run (set screen) |
| | `F` | rerun the failed runs (set screen), builds (tree screen) or the open failed build's failed jobs (plan screen); asks first |
| | `x` | remove an added variable or repository branch (run form, set vars prompt) |
| Go | `o` | open the selection's Bamboo URL in the browser |
| | `y` | copy the selection's Bamboo URL |
| | `S` | switch server |
| | `P` | filter by project |
| | `b` | switch plan branch |
| Meta | `?` | help |
| | `q` `ctrl-c` | quit |

`y` copies through the terminal (OSC 52), so it works over SSH and in WSL with Windows Terminal. `o` needs a browser opener; on WSL it falls back to the Windows browser when no Linux opener is installed (see "Open it in Bamboo" in the [tour](tour.md)).

When a build or tree you are watching finishes, the UI rings the terminal bell once. `bell: false` in the machine config turns it off.
