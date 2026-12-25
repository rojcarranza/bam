# Try bam locally, without a Bamboo

You can run the whole CLI, including the terminal UI, against a fake Bamboo
built from this repository's test fixtures. No server, no token, no network.
Useful for trying bam before you point it at something real, and for working
on bam itself.

You need Go 1.26 or newer, `git`, `make`, and two terminals.

## 1. Get the code and install `bam`

    git clone https://github.com/rojcarranza/bam.git
    cd bam
    make install

This installs `bam` into Go's bin directory (`go env GOPATH`/bin, usually
`~/go/bin`), so every command below is just `bam`. The version string comes
from `git describe`, so `bam version` prints the tag you are on, or the commit
if the clone has no tags yet. Re-run `make install` after each change.

## 2. Check that `bam` is on your PATH

    type bam            # should print <GOPATH>/bin/bam

If it prints nothing, add Go's bin directory to your shell profile:

    grep -q 'go/bin' ~/.zshrc || echo 'export PATH="$HOME/go/bin:$PATH"' >> ~/.zshrc
    source ~/.zshrc

Use `~/.bashrc` instead for bash. On a non-interactive shell, Go itself may not
be on your PATH either; see [SETUP.md](../SETUP.md).

If you would rather keep the binary inside the clone, `make build` writes
`bin/bam` and leaves your PATH alone; then run `./bin/bam` everywhere below.

## 3. Start the fake Bamboo (first terminal)

From the repository root:

    make stub

It prints the address it is serving and the two variables that point bam at
it, then stays in the foreground:

    fake Bamboo on http://127.0.0.1:7990, fixtures from internal/provider/bamboo/testdata
    drive it with: BAM_URL=http://127.0.0.1:7990 BAM_TOKEN=devtoken bam

Leave this terminal running. It logs every request bam makes, which is the
fastest way to see what a command actually does. Pass `ARGS` to change the
address, for example `make stub ARGS='-addr 127.0.0.1:8085'`.

## 4. Point bam at it (second terminal)

    export BAM_URL=http://127.0.0.1:7990
    export BAM_TOKEN=devtoken

`BAM_URL` defines the reserved server alias `env`, and `BAM_TOKEN` is the
token for that server only. Your configuration files are still read for things
like presets and colour, but the server and the token now come from the
environment, and nothing is written to them or to your keychain. The stub
accepts any token value; it only checks that one was sent.

Confirm the two ends agree. Pass a plan, because without one `doctor` has
nothing to probe the optional capabilities against:

    bam doctor --plan PROJ-BUILD

Everything should be a `✓` down to `failed tests`. The last line, `stop
builds`, stays `–` until you cancel a build for the first time: stopping has
side effects, so bam never probes it.

## 5. Open the terminal UI

    bam

`bam` opens on a table of every plan in the configured projects: `OPS-BUILD`,
`OPS-OLD`, `PROJ-BUILD` and `PROJ-OLD`, each with its last build's state,
number, age and trigger. The header reads `bam · env · 9.6.2 · jdoe`. From there:

- `j` / `k` to move, `/fail` to keep the failed plans, `s` to change the sort.
- `enter` on a plan to open its builds in the panels, `enter` again to open
  one. `#481` is a failed build with stages and failed tests. `esc` from the
  Plans panel returns to the table.
- `l` on a failed build to read the failing job's log.
- `R` to open the run form, then `d` to dry-run it or `ctrl-R` to start a
  build. The build is simulated: queued for 5 seconds, running for 10, then
  successful, so the watch view has something to show.
- `:presets` for the presets table, `:plans` to come back, `?` for help, `q`
  to quit.

## 6. Or drive it from the command line

    bam project list
    bam plan list PROJ
    bam plan vars PROJ-BUILD
    bam build list PROJ-BUILD
    bam build show PROJ-BUILD-481
    bam logs PROJ-BUILD-481 --failed
    bam run PROJ-BUILD --var cluster_type=k8s --watch --no-tui
    bam build cancel PROJ-BUILD-902      # use the key the previous command printed

Add `--json` to any read command to see the machine-readable form, and
`--debug` to log the HTTP requests bam sends.

To watch a build trigger a child plan, restart the stub with
`make stub ARGS='-child PROJ-OLD -child-fails'`: each build you trigger then
queues a `PROJ-OLD` build when it ends, and that build fails. `bam run
PROJ-BUILD --var cluster_type=k8s --watch` follows both as a tree and ends
with the failed build's link.

To try `repositories:`, restart the stub with `make stub ARGS='-repo app=develop'` and run `bam run PROJ-BUILD --branch main --repository app=feature/PROJ-101 --dry-run`. The stub's finished jobs report the repository `app` building `develop`, so bam prints the Repositories tab link and would wait for Enter before triggering; `--repository app=develop` matches and triggers with no question.

## 7. Optional: try presets

Presets live in configuration rather than on the server, so they need a file.
Point `BAM_PRESETS` at a throwaway one instead of your real `~/.config/bam/presets.yaml`.
Give it a folder of its own, since bam also reads the `presets/` directory beside it:

    mkdir -p /tmp/bam-try
    cat > /tmp/bam-try/presets.yaml <<'YAML'
    presets:
      smoke:
        plan: PROJ-BUILD
        variables:
          cluster_type: k8s
        options:
          cluster_type: [k8s, dcos]
        required: [cluster_name]
    YAML
    export BAM_PRESETS=/tmp/bam-try/presets.yaml

    bam preset list
    bam run smoke --dry-run                          # refused: cluster_name is required
    bam run smoke --var cluster_name=beta --watch --no-tui

## 8. Stop and clean up

Press `ctrl-c` in the first terminal, or `pkill -f bamboostub`. Then, if you
want the environment back as it was:

    unset BAM_URL BAM_TOKEN BAM_CONFIG BAM_PRESETS
    rm "$(go env GOPATH)/bin/bam"                    # only if you ran make install
    rm /tmp/bam-local.yaml
    rm -r /tmp/bam-try                               # only if you tried presets

## Check bam against lab plans on a real Bamboo

The stub answers from recordings. To check bam against real builds, and to
make those recordings again, both the end-to-end suite and the recorder can
run a lab: one project on your own Bamboo whose plans have fixed keys and
outcomes. The plans are not defined in this repository, so create them once on
your server. `LAB` below stands for your project's key. Name each plan after the
end of its key: `Tree`, `OK`, `Leaf` and so on.

| Plan | What it does | Must end |
| --- | --- | --- |
| `LAB-TREE` | on success triggers `OK`, `FLAKY` and `SLOW` | successful, in seconds |
| `LAB-OK` | two stages of one job each, `Build` and `Test`; on success triggers `LEAF` | successful, with green tests |
| `LAB-LEAF` | one job | successful |
| `LAB-FLAKY` | three tests: `compiles`, `parses_config` and `talks_to_bamboo` | on the first attempt of each build, failed: the last two fail with "`<test>` failed on purpose". Successful when that build is restarted |
| `LAB-SLOW` | three stages of one minute, the first with the job key `ONE`, each printing `tick 1/30` to `tick 30/30` and then `<plan key> passed` | successful |
| `LAB-ORPHAN` | one job that no plan and no test triggers | never runs |
| `LAB-VARS` | prints its variables as `bamboo_<name>=<value>`: `env` (`dev`), `release` (empty), `db_password` (`changeme`), `outcome` (`pass`) | failed when `outcome` is `fail`, else successful |
| `LAB-FAIL` | prints `tick 1/3` to `tick 3/3`, then `deliberate failure (<plan key>)`; no tests | failed |

Tell bam about the server and log in once, as in
[SETUP.md](../SETUP.md#your-bamboo-for-development); both tools read bam's own
configuration. The token must be an administrator's, because Bamboo shows its
agents to nobody else, and at least one agent must be online. Both tools first
check the plans and the agents, and stop before triggering anything if one is
missing.
Run one of them at a time: Bamboo starts no triggered child build while an
older build of that plan is still running, so two runs spoil each other's tree.

Run the scenario:

    make e2e ARGS='-lab LAB'                         # about nine minutes on one agent
    make e2e ARGS='-lab LAB -test.run TestLab/tree'  # one part

It runs the plans with bam, prints every bam command with its output, and
checks what bam shows: the build tree, a failed child restarted to green, the
failed tests, whole logs, following and cancelling a running build, the
variable rules and the masking.

Record the fixtures again:

    make record ARGS='-lab LAB'                      # about five minutes on one agent
    make check-fixtures
    go test ./internal/provider/bamboo

This rewrites `internal/provider/bamboo/testdata/recorded/` from the plans
above, with the project recorded as `LAB` and the server as
`bamboo.example.com`. The run ends with a list of the recordings it left alone
because no lab plan can produce them, and what each one needs instead. Read
every changed file before committing, and see
[SETUP.md](../SETUP.md#your-bamboo-for-development) for what the recorder
replaces.

Run a set on the lab:

    make e2e ARGS='-test.run TestSetSmoke -set-plans LAB-LEAF,LAB-VARS'

It runs the named plans as one set and fails unless every build in it
succeeds. Name two or more plans that pass, the first two different, and none
that triggers another of them: Bamboo refuses a second build of a plan that
allows one at a time.

Rerun a failed set on the lab:

    make e2e ARGS='-test.run TestSetRerunSmoke -set-rerun-plan LAB-FLAKY'

It runs the plan as a set, reruns it with `bam set rerun --failed`, and fails
unless the first run ends with a failed build and the rerun restarts that build
to success. Name a plan whose builds do both, as `LAB-FLAKY` does.

Pass `-server ALIAS` to any of these commands when the lab is not on the
server bam would use in this directory.

## If something does not work

| Symptom | Cause and fix |
| --- | --- |
| `bam: command not found` | `make install` was skipped, or Go's bin directory is not on your PATH; run `type bam` and step 2 again |
| `bam version` prints an older commit | the binary is stale; run `make install` again after every change |
| `connection refused` | the stub is not running, or is on another port; check the first terminal |
| `no fixtures in internal/provider/bamboo/testdata` | `make stub` was run from somewhere other than the repository root; `cd` there or pass `-fixtures` |
| every command says the token is invalid | `BAM_TOKEN` is unset; the stub requires some value, not a valid one |
| `bam` prints help instead of opening the UI | output is piped, the terminal is dumb, or `BAM_NO_TUI` is set; use `bam ui` |
| plans list on the stub but not on your own server | the stub answers for any key; a real Bamboo does not. Check `bam doctor` against that server |

The stub is `tools/bamboostub`; [SETUP.md](../SETUP.md) covers it from the
contributor's side, along with the rest of the development workflow.
