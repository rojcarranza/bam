## bam set resume

Continue an interrupted or timed-out set run

### Synopsis

Continue an interrupted or timed-out set run under its own id: the runs that
have a build are watched, and the ones that never started are triggered.
A run is also interrupted when Bamboo stayed out of reach for 10 minutes or
its answer to a trigger or restart was lost.
When a trigger went out and bam never got Bamboo's answer,
resume lists the plan's builds that could be that run's and asks which it is.
Without a terminal it exits 2 and names them; answer with --build.

```
bam set resume [set|id] [flags]
```

### Examples

```
  bam set resume
  bam set resume release
  bam set resume release-20260929T101500Z --var version=1.4.0
  bam set resume release --build PROJ-BUILD-482
```

### Options

```
      --build string         for a run whose trigger went unanswered: the key of the build to watch, or new to start one
      --file string          the train file of a file set, when it has moved since the run
      --force[=true|false]   take over the lock of a set run on another computer that is gone
  -h, --help[=true|false]    help for resume
      --var stringArray      variable name=value; give again every --var the run was started with (repeatable)
```

### Options inherited from parent commands

```
      --color string             color output: auto, always or never
      --debug[=true|false]       log HTTP requests to stderr
      --json[=true|false]        print JSON
      --no-tui[=true|false]      never open the terminal UI
      --read-only[=true|false]   refuse every command that changes something in Bamboo (also BAM_READ_ONLY=1 or read_only: true in the config)
      --server string            server alias to use
```

### SEE ALSO

* [bam set](bam_set.md)	 - Release trains: presets run in ordered stages

