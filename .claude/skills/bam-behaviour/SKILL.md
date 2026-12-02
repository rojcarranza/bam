---
name: bam-behaviour
description: How bam picks a server, resolves run variables and caches Bamboo capabilities. Use when changing server selection, variable handling, bam run or the capability cache.
---

# bam behaviour

- **Variable precedence** (`app.ResolveVars`): plan values < target `defaults` < `--from` build < `--var`.
  Then: unset `${ENV}` refs, `required`, `options` → usage errors before any trigger.
  Undeclared `--var` names warn, not fail (they may override Bamboo globals).
  Only changed variables are sent.
- **Capabilities.**
  Optional Bamboo features (plan variable path, build variable read-back, log path, failed tests, stop) are learned lazily and cached per origin in `$XDG_CACHE_HOME/bam/capabilities.json`; stale after 7 days or a server version change.
- **Server selection** (`config.SelectServer`): `--server`, `BAM_SERVER`, `BAM_URL`, target `server`, machine `repos` entry, project `default_server`, machine `default_server`, sole server.
  Repo-scoped settings beat the machine's global default.
