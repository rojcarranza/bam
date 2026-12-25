# JSON output

Every read command accepts `--json` and prints one JSON document to stdout. `watch --json` and `run --watch --json` print NDJSON for the one build, not the builds it triggers: one event per line, ending with `{"type":"done","build":{...}}`. `build tree --watch --json` follows the whole tree.

Rules:

- every entity has `key` and `url`
- times are RFC3339 UTC strings or `null`
- durations are integers in `*_ms` fields
- lists are `[]`, never `null`
- secret values are `"********"`
- errors are plain text on stderr; the exit code gives the class

Within a major version fields are only added, never renamed, retyped or removed.

## Build

    {"key":"PROJ-BUILD-45","url":"...","plan_key":"PROJ-BUILD","plan_name":"Build and test","branch":"","number":45,"state":"failed",
     "reason":"Manual run by jdoe","custom_build":false,"labels":[],"queued_at":null,
     "started_at":"2026-09-12T11:56:20Z","finished_at":"2026-09-12T12:00:00Z","queue_duration_ms":0,
     "duration_ms":220000,"agent":"","revisions":[],"stages":[{"name":"Test","state":"failed",
     "duration_ms":31000,"jobs":[{"key":"PROJ-BUILD-INT-45","url":"...","name":"Integration",
     "state":"failed","duration_ms":31000,"queue_duration_ms":0,"checkout_duration_ms":0,"agent":""}]}],"failed_tests":[],"failed_test_details":[]}

- `failed_test_details`: each failed test as `{"name":"...","message":"..."}`, in the order of `failed_tests`.
  `message` is the error text Bamboo reports, and is `""` when the server gives none.
  Secrets in it are `********`: a value after a secret-looking name (`db_password=...`), and, wherever it stands, a value your presets and sets read from `${ENV}` or give a secret-named variable.
- `queue_position` and `queue_length`: a queued build's place in the server's queue, counted from 1, and how many builds are queued. Both are absent when the build is not queued or the server cannot list its queue.
- `queued_at` and `queue_duration_ms`: when the build joined the queue and how long it waited for an agent, taken from its jobs (the wait is the longest job of each stage, summed over the stages); `null` and `0` when Bamboo does not say. Each job has `queue_duration_ms` (its wait for an agent) and `checkout_duration_ms` (its checkout), `0` when unknown.
- `why`, `why_case`, `any_agent_can_run` and `agents_that_can_run`: why a queued build waits, in words, as one of `no_agent`, `busy`, `next` or `ahead`, whether any agent can run its jobs, and the names of the agents that can (only when three or fewer). Each is absent when bam cannot tell: Bamboo shows which agents can run a job, and whether they are free, only to administrators. bam reads which jobs each agent can run once an hour, so a job queued since that read that no agent's list names has no `any_agent_can_run` or `agents_that_can_run` until the next read.
- `plan_name`: the plan's short name, as Bamboo shows it. For a branch build it is the master plan's name; `branch` holds the branch.

`state` is one of `queued`, `running`, `success`, `failed`, `stopped`, `skipped`, `not_built`, `unknown`.

A running build carries the server's duration estimate as well:

    "progress":{"percent":0.55,"average_ms":180000,"elapsed_ms":99000,"remaining_ms":81000,"stage":"Deploy","source":"bamboo"}

`percent` is a number between 0 and 1, `average_ms` the plan's average build duration, and `stage` the stage running now. The whole `progress` object is absent when the build is not running, or when no estimate can be had: Bamboo answers without a valid estimate, or it reports no progress and the plan branch's history gives none (fewer than 3 successful builds, or the history could not be read). `stage` is absent when the server does not name one. `source` says where the estimate comes from: `bamboo`, or `history` when the server reports no progress and bam estimates from the median of the plan branch's last 10 successful builds (at least 3).

## Plan

`plan list --json` and `plan show --json` give each plan an `enabled` boolean, and `plan branches --json` and the branches in `plan show --json` give one to each branch. It is `false` for a plan or branch that Bamboo has disabled; the text output marks those with `(disabled)`. When Bamboo leaves the flag out, `enabled` is `true`.

`plan show --json` includes a `"variables_error"` string field when the plan's variables could not be read (for example, when the Bamboo server does not expose the variables endpoint). The field is omitted entirely when reading the variables succeeds.

## Run

`run --json` without `--watch`, and `run --dry-run --json`, print one document:

    {"key":"PROJ-BUILD-46","url":"...","plan_key":"PROJ-BUILD","branch":"","revision":"9b30b9a...","revision_from":"PROJ-BUILD-41","variables":{"env":"qa"},"warnings":[]}

`key` and `url` are `""` on a dry run. `revision` is the commit sent to Bamboo, `""` for the newest. `revision_from` is the build whose commit `--revision from` reused, `""` otherwise. `variables` holds the changed variables only, secrets masked. `warnings` repeats the warnings printed to stderr (an undeclared `--var`, or on a dry run a plan disabled in Bamboo), `[]` when there are none.

`repositories` is the branch each repository of the plan branch must build for this run (the preset's entries with `--repository` laid over), `{}` without any. `repo_branches` is always empty (`[]`); the field stays so existing readers keep working.

When the plan branch does not build the wanted branches and the output is JSON, bam stops before triggering and prints the Repositories tab link in the error.

`preset list --json` and `preset show --json` give each preset a `repositories` object, keyed by repository name, `{}` when it has none.

## Cancel and rerun

`build cancel --json` prints `{"key":"PROJ-BUILD-46","url":"...","stopped":true}`. When the build had already finished, `stopped` is `false` and `state` holds its final state. With `--dry-run` it stops nothing and prints `{"key":"PROJ-BUILD-46","url":"...","state":"running","stopped":false}`, where `state` is the queued or running state of the build it would stop.

`build rerun --json` without `--watch` prints `{"key":"PROJ-BUILD-45","url":"...","restarted":true}`. With `--watch` it prints the watch events instead. With `--dry-run` it restarts nothing and prints `{"key":"PROJ-BUILD-45","url":"...","state":"failed","restarted":false}`.

## Plan statistics

`plan stats --json` prints one document over the plan's last builds (`--last`, default 20):

    {"plan_key":"PROJ-DEPLOY","branch":"","builds":20,"first":381,"last":400,
     "from":"2026-09-30T08:00:00Z","to":"2026-10-06T08:00:00Z",
     "passed":16,"failed":4,"other":{"stopped":1},"success_rate":0.8,
     "duration":{"median_ms":250000,"p90_ms":362000,"max_ms":580000,"max_build":388,"of":16},
     "streak":{"state":"success","count":3},
     "failing_jobs":[{"name":"Integration tests","failures":3,"last_build":397}],
     "warnings":[]}

`wait` is the jobs' wait for an agent over the window: `{"median_ms":4000,"p90_ms":38000,"share":0.12,"jobs":40}`, where `share` is the part of all job time (waiting plus running) spent waiting. `wait_earlier` is the same over the window before it; it is `null` unless `--last` is at most 50 and that window had jobs. `slowest_stages` and `slowest_jobs` list up to three by median run time of successful runs, a job named in more than one stage shown as `Stage / Job`: `{"name":"Test","median_ms":300000,"runs":16,"earlier_median_ms":240000}`, with `earlier_median_ms` `0` when the window before has no run. `unread_builds` counts finished builds whose jobs could not be read; `wait` is `null` when no job could be.

Queued and running builds are not counted. `other` counts stopped, not built and skipped builds by state; `success_rate` is passed ÷ (passed + failed). `duration` is over passed builds only, and the median and p90 are real build durations. `success_rate`, `duration` and `streak` are `null` when there is nothing to compute them from, and `from`/`to` when no build was read. A failed build whose jobs could not be read counts under the job name `(unknown)` and adds a warning.

## Build tree

```json
{"state": "failed", "warnings": [], "root": {"plan_key": "PROJ-API", "status": "failed", "build": {...}, "children": [
  {"plan_key": "OPS-AUDIT", "status": "not_run", "build": null, "children": []}
]}}
```

- `state`: `success`, `failed` or `running`.
- `status`: the build's state, `not_run` for a configured child that never ran, or `loop` for a build already shown above (its `children` is empty). `superseded` marks an older run of the same child plan: its `build` and `children` are kept, and it does not count toward `state`.
- `from_log`: `true` for a build its parent's job log links to (a script started it through the REST API and printed its page), `false` for one whose reason names its parent. `stage` names the parent's stage whose job started it, and is present only with `from_log`.
- `build`: the `bam build show --json` document, without `progress`; `null` for `not_run`.
- `--watch --json` writes one such document per change, one per line.
- `timing`: present only with `--timing`: `{"start":"2026-10-08T09:00:00Z","duration_ms":304000,"unfinished":0,"builds":[{"key":"PROJ-API-7","plan_key":"PROJ-API","depth":0,"queued_offset_ms":0,"wait_ms":4000,"started_offset_ms":4000,"run_ms":300000,"finished_offset_ms":304000,"timed":true}]}`. `builds` lists the finished builds of the tree, parents first; never-run, `skipped`, `loop` and `superseded` builds are left out, as are the builds a superseded run started; `unfinished` counts the builds left out because they had not finished. Offsets are milliseconds from `start`, the earliest queue time in the tree. A build with `"timed":false` has no usable times from Bamboo, and its offsets and durations are `null`; `start` is `null` and `duration_ms` is `0` when no build has times.

## Build investigation

`build investigate --json` prints one document:

    {"build":{...},"likely_cause":"Error: quota exceeded (job TF)","jobs":[{"key":"PROJ-PROV12-TF-8","url":"...",
     "name":"Terraform","stage":"Apply","short":"TF","errors":[{"line":2,"text":"Error: quota exceeded",
     "pattern":"error","start":1,"context":["terraform apply","Error: quota exceeded"],"count":1}],"skipped_lines":0,"hidden_errors":0}]}

- `build`: the `bam build show --json` document, without `progress`.
- `jobs`: the failed jobs in stage order; `[]` when the build did not fail. A job whose log matched no pattern has `"errors":[]`.
- `likely_cause`: the first error of the first job that has one, `""` when none matched.
- `line` and `start` are 1-based log line numbers; `context` starts at `start` and holds the error line with `--context` lines either side. `count` is how often the same error text appears in the log.
- `skipped_lines`: how many lines at the start of a very long log were not read (Bamboo returns only its last part); `0` when the whole log was read. `line` and `start` still count from the start of the whole log.
- `hidden_errors`: how many more error blocks the job's log has beyond `--max`; `0` when all are shown.
- `pattern` is one of `error`, `fatal`, `maven`, `gradle`, `go-test`, `unittest`, `pytest`, `npm`, `panic`, `traceback`, `exception`, `bamboo-error`, `bamboo-task`. `bamboo-error` is the last line the job wrote to its error output before the task failed; it is reported, first, only when no tool's line names the error.
- Secrets in `likely_cause`, `text`, `context`, `changes` and the failed tests' messages are `********`, as in the text output: a value after a secret-looking name (`db_password=...`), and, wherever it stands, a value your presets and sets read from `${ENV}` or give a secret-named variable. bam cannot know a secret that only Bamboo or the script holds, so such a value shows if the build itself printed it.
- `changes`: `null` without `--compare`. With it, `{"since":{...},"revisions":[{"name":"app","was":"9f8e7d6...","now":"a1b2c3d..."}],"variables":[...]}`. `since` is the last successful build of the same plan or branch before this one (a build document, `null` when none). `revisions` are by repository name, `variables` by variable name, both sorted by name and listing only what differs; `was` or `now` is `""` for a value present in one build only. Secret values are `********`. `variables` is `null` when the server cannot read build variables back.

## Events

    {"type":"state","time":"...","build_key":"PROJ-BUILD-45","state":"running","progress":{"percent":0.55,"average_ms":180000,"elapsed_ms":99000,"remaining_ms":81000,"source":"bamboo"}}
    {"type":"stage","time":"...","build_key":"PROJ-BUILD-45","name":"Test","state":"running"}
    {"type":"job","time":"...","build_key":"PROJ-BUILD-45","name":"Integration","key":"PROJ-BUILD-INT-45","state":"failed"}
    {"type":"done","time":"...","build_key":"PROJ-BUILD-45","state":"failed","build":{...}}

`state`, `stage` and `job` events carry `progress` while an estimate is available, from Bamboo or from the plan's history, with its `source`. `done` and error events never do: a finished build has a duration, not an estimate.

## Setup checks

`whoami --json` prints one row per configured server, sorted by alias (only the `--server` one when given):

    [{"alias":"work","url":"https://bamboo.example.com","user":"jdoe","full_name":"J Doe","error":""}]

`error` is `""` when the server answered. Otherwise `user` and `full_name` are `""` and `error` holds the message with its hint, for example `no token for server "lab" (https://bamboo.lab.example) (try: bam login lab)`. The rows are printed either way; the exit code is that of the first server that failed.

`doctor --json` checks the selected server and prints `{"checks":[{"name":"config","status":"ok","detail":"..."},...]}` in the order the checks ran: `config`, `server`, `token`, `auth`, then one per capability probed. `status` is `ok`, `error`, `unsupported` or `skipped`; `detail` is the path, server, user or reason shown in the text output, and for an `error` the message with its hint. Checks that depend on a failed one are left out. The exit code is that of the first check that failed.

## Sets

`set run --json` and `set resume --json` print NDJSON, one set event per line:

    {"type":"stage_start","time":"...","set":"release","id":"release-20260929T101500Z","stage":0}
    {"type":"run_triggered","time":"...","set":"release","id":"...","stage":0,"target":"publish-specs","build":{...}}
    {"type":"run_event","time":"...","set":"release","id":"...","stage":0,"target":"publish-specs","build":{...},"event":{"type":"state",...}}
    {"type":"run_done","time":"...","set":"release","id":"...","stage":0,"target":"publish-specs","build":{...},"state":"success"}
    {"type":"stage_done","time":"...","set":"release","id":"...","stage":0,"state":"success"}
    {"type":"set_done","time":"...","set":"release","id":"...","stage":1,"state":"failed"}

`stage` counts from 0. `run` is the run's name (`deploy[env=qa]` for a matrix run; the preset otherwise), and `target` its preset. `rerun` is the run's restart count on a `run_triggered` that restarted a build (`bam set rerun --failed`), and 0 on every other event. `event` is the watch event object above, unchanged; progress-only watch events are left out. A run that could not trigger ends with `run_done` carrying `"state":"failed"` and an `error` object (`kind`, `what`, `why`, `try`). The last line is `set_done`, or `set_error` with an `error` when the set could not go on (a set timeout, a record that could not be written, Bamboo out of reach for 10 minutes, or a lost answer to a trigger or restart; the last two leave the record `interrupted`). A set stopped by Ctrl-C ends without either.

`set status --json` prints the record: `id`, `set`, `origin`, `repo`, `status` (`running`, `successful`, `failed`, `interrupted`, `timed_out`), `started_at`, `finished_at`, `var_names`, `file` (the train file, for a set run from one), and `stages[].runs[]` with `target`, `name`, `plan_key`, `build_key`, `state`, `reruns`, `error`, `restart` (`true` on a run `bam set rerun --failed` still has to restart; absent otherwise), and `trigger_sent_at` (when bam sent a trigger whose answer it never recorded; absent otherwise). Where the build could be fetched, `state` is its live state and `build` is the build object.

`set history --json` prints an array of these records for this repository, newest first, with the recorded states and no `build` objects.

`set list --json` and `set show --json` print each set's `name`, `timeout_ms`, `defined_in` and `stages[][]` of `{target, plan_key, branch, vars, matrix, runs}` (`plan_key` and `branch` from the preset, `branch` empty for the plan default; `matrix` only on a run that has one, as configured; `runs` the run names it expands to); secret values are masked and `${ENV}` references are shown as written. `set run --dry-run --json` prints `name`, `origin`, `warnings` and `stages[][]` of `{target, name, plan_key, branch, variables}`, with the changed variables only, masked.

## Status

`bam status --json` is `{"builds":[...]}`, newest first with the build of the checked-out branch before all. Each build has `key`, `url`, `state`, `plan_key`, `branch`, `preset`, `server`, `started_at`, `here` (true for the build of the checked-out branch), and `progress` for a running build with an estimate (the object described under Build). A build the server could not be asked about has no `state` and an `error` string instead. `builds` is `[]` when nothing was started in the last day.

## Queue and agents

`bam queue --json` is a list of `{"position":1,"key":"PROJ-BUILD-45","url":"...","plan_key":"PROJ-BUILD","number":45,"reason":"Manual build","waited_ms":420000,"waited_at_least":false}` (with the `why` fields above when known), first in line first; `waited_ms` is how long the build has waited, read from the build's own record, and `waited_at_least` is true when bam did not read the wait (the record gave no start, or the build is past the first 25 whose records bam reads) and `waited_ms` is then 0; the text output shows a dash; `[]` when nothing waits. `bam agent list --json` is a list of `{"id":1,"name":"linux-1","type":"REMOTE","online":true,"enabled":true,"busy":false}`. `--mine` keeps the agents whose names start with one listed under `agents:`, and `bam agent mine list --json` is that list of name starts. A queued build waits for an agent that is online, enabled and not busy. `bam agent show NAME --json` adds to the agent's fields `builds_scanned` (the builds bam could read), `jobs_scanned`, `jobs_unknown` (jobs whose log names no agent or could not be read), `now` and `recent` (lists of `{key, build_key, name, state, duration_ms}`), `this_agent` and `other_agents` (`{jobs, failed, failure_share}`), `other_agents_count` and `failing_more_than_others` (true when the agent failed at least 5 jobs, the other agents finished at least 5, and its failure share is at least twice theirs). `bam build show --json` fills `agent` on the build and on each job, from the job's log. `bam agent disable NAME --json` and `bam agent enable NAME --json` (which need `--yes` to change an agent) print `{"id":2,"name":"linux-2","enabled":true,"changed":true}`; `changed` is false when the agent was already in that state.

## Board

`bam top --json` is one document: `generated_at`, `server` (`alias`, `url`, `version`), `needs_you` (a list of `{"kind","text"}`; kind is `agent_offline`, `agent_down`, `agent_disabled`, `queue_wait`, `pin_failed`, `pin_child_failed` (a pipeline a pin's build started failed; `bam top --tree` or the board reads them) or `pin_slow`; with `agents:` set, your agents that are down or disabled come as `agent_down` and `agent_disabled` instead of `agent_offline`), `agents`, `queue` (kept for compatibility, always `[]`), `queue_length` and `pins`.

Each pipeline in `pins` has `branches`: the plan branches that built in the last 7 days, newest first, at most 10, each shaped like a pipeline (`pin`, `name`, `plan_key`, `branch`, `results`, `current` and the rest, with an empty `branches`), and `branches_more`, how many more there were. Both are empty for a pin written with a branch or a preset.

- `agents` is `{"total","online","busy","offline","disabled","away":[...]}`, where `away` lists the agents that are offline or disabled in the shape of `bam agent list --json`. `online` and `busy` count enabled agents that are connected. When Bamboo refused the agent list, `agents` is `null` and `agents_note` says so.
- With `agents:` set, and without `--all`, `agents` gains `mine`: `{"starts":[...],"building","idle","down","disabled","agents":[...],"no_match":[...]}`. Each agent is `{"name","state"}`, where `state` is `building`, `idle`, `disabled` or `down`; a building agent whose build bam found also has `build`: `{"job","build_key","plan_key","plan_name","branch","group","started_at"}` (`branch` and `group`, the pin group, are left out when none applies), an agent running a deployment has `deployment` instead: `{"project","environment","release","url","started_at"}`, and `mine.work_note` says why some builds could not be looked up, when they could not; an agent Bamboo no longer lists also has `"gone":true` and `last_seen`. `no_match` lists the name starts no agent matches.
- `queue` is `[]`: the board no longer lists the queue (use `bam queue --json`). `queue_length` is how many builds the server's queue holds, and `queue_others` repeats it for older readers. When Bamboo refused the queue, `queue_length` is 0 and `queue_note` says so. `queue_wait` in `needs_you` is now raised only for a build of a pinned pipeline that waited over 5 minutes for an agent.
- `pins` is a list of `{"name","pipelines":[...]}`. A pipeline has `pin`, `name` (the plan's name, when known), `plan_key`, `branch`, `results` (the last 10 finished builds, newest first, each `key`, `url`, `number`, `state`, `started_at`, `duration_ms`), `current` (the queued or running build, or `null`), `progress` (as under Build, when the running build has an estimate), `last_duration_ms`, `usual_duration_ms` (0 when the history is too short) and `error` when the pipeline could not be read. With `--tree`, a pipeline whose build started other pipelines also has `tree`, the document `bam build tree --json` prints, and `pin_child_failed` needs-you lines for the ones that failed.

`bam pin list --json` is a list of `{"group","pins":[...],"names":{...}}`, where `names` maps each pin of the group that is a plan key to the plan's name; it is left out when no name could be read from the server.
