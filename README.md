# bam

The command line for Atlassian Bamboo: run a plan, follow the build and read why it failed, without the browser.

![bam run starts the CI plan and follows it and the plans it triggered until they finish](docs/demos/gifs/run-watch.gif)

Bamboo costs a page load per step: find the plan, fill in its variables, start it, then click through each child plan to its log.
bam does the same from the terminal you already have open.

- **One word to run a plan.** Save its variables as a preset, then `bam run deploy-qa`.
- **Mistakes caught early.** `--dry-run` refuses a wrong variable before the build is queued.
- **The whole build in one view.** `bam watch` follows a build and every plan it triggers.
- **Safe for scripts and AI agents.** JSON output, a `--read-only` switch and meaningful exit codes.

See every command in the [tour](docs/tour.md), and [`VISION.md`](VISION.md) for what bam is and is not.

## Install

Linux, macOS and Windows, with Bamboo Data Center 9 or newer and a personal access token.
Pick the newest version on the [releases page](https://github.com/rojcarranza/bam/releases) and put it in `v`:

```sh
v=0.5.0
mkdir -p ~/.local/bin
curl -fsSL "https://github.com/rojcarranza/bam/releases/download/v${v}/bam_${v}_linux_amd64.tar.gz" | tar -xz -C ~/.local/bin bam
bam version
```

macOS, Windows, WSL and `go install`: see [Install](docs/install.md).

## Quick start

You need a personal access token: in Bamboo, open your profile, then Personal access tokens, then Create token.

```sh
bam server add work --url https://bamboo.example.com --project PROJ   # add your server
bam login work                                                       # paste the token when asked
bam doctor                                                           # check every feature bam uses
bam run PROJ-BUILD --watch                                           # start a build and follow it
```

`bam run` prints the queued build, then a tree of the build and the plans it triggers, and exits 0 when every build succeeded.
Ctrl-C stops watching, never the build.
If bam has just asked Bamboo to start or rerun a build, Ctrl-C waits up to 10 seconds for the answer and prints it; a second Ctrl-C stops at once.

## Usage

```sh
bam plan list PROJ                  # find a plan
bam plan vars PROJ-DEPLOY           # see the variables it takes
bam preset add deploy-qa --plan PROJ-DEPLOY   # save it once, with its variables
bam run deploy-qa --dry-run         # check a run before it starts
bam run deploy-qa --watch           # start it and follow it
bam watch --last                    # follow the build you started last
bam build investigate --last      # read why it failed
bam logs --last                     # read the failing log
bam build rerun --last              # restart only what failed
bam open --last                     # open it in Bamboo
```

Typing `bam` alone opens a terminal UI.
Every command has `--help` and `--json`; the full list is in the [command reference](docs/cli/bam.md).

## Documentation

- [Tour](docs/tour.md) - every command as a short recording, and the terminal UI.
- [Install](docs/install.md) - macOS, Windows, WSL and `go install`.
- [Configuration and presets](docs/configuration.md) and [presets](docs/presets.md) - servers, variables and re-running with other values.
- [Authentication](docs/authentication.md) - tokens, the keychain and the credentials file.
- [Using bam in CI](docs/ci.md), [with AI agents](docs/agents.md) and [JSON output](docs/json.md).
- [Troubleshooting](docs/troubleshooting.md) and [Try bam locally, without a Bamboo](docs/try-locally.md).
- [Changelog](CHANGELOG.md) - what changed in each release.

## Contributing

Build with `make build`, then run `make test` and `make lint`.
Toolchain setup for macOS and Linux is in [SETUP.md](SETUP.md).

## License

MIT. See [LICENSE](LICENSE).
