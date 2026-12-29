#!/bin/sh
# The proof check of the new-project skill: runs every proof the design's rules have, and refuses
# a rule whose piece is marked done while its proof is missing, unfinished or failing.
#
#   proofs.sh [--fresh] [rule]...    check every rule, or only the ones named
#
# Several rules are checked at once, up to one for each processor and within half the memory, the longest first.
# So a rule's cases must not need a port, a file or a folder that another rule's cases use at the same time.
#
# A design proof is TLC on both setups, or Lean's build, audit and kernel check. One that passed is saved in the tools
# folder, and used again only while the text of every file it reads, the tools' versions, the settings and this script
# are the same, in the same clone of the project. A rule's cases always run. With --fresh, or where CI is set as GitHub
# Actions does, every proof runs, and only there would a wrongly saved proof show. So run "proofs.sh --fresh" before a
# release.
# --fresh also sets NEW_PROJECT_FRESH=yes for the cases, so a script there that keeps a build can leave it.
#
# A Lean rule R1 has proofs/Rules/R1.lean with "theorem R1", and once its piece is done
# proofs/cases/R1.txt (one case a line), R1.lean and R1.sh, which answer each case with one line.
# A TLA+ rule R2 has proofs/tla/R2.cfg and R2.broken.cfg, and once its piece is done
# proofs/cases/R2.sh, which replays the broken order on the shipped code.
#
# Needs Git, curl and, for TLA+, Java 11 or newer. Lean and the TLA+ tools are fetched once into
# NEW_PROJECT_TOOLS, by default ~/.cache/new-project, and checked against the hashes below.
# NEW_PROJECT_PLAN names the commit to judge: the rules and pieces are read from it, and it has to hold every proof,
# byte for byte as it is here. A Git attribute or setting can write a file as other text, and is then refused.
# Without it all are read from the files here, which can be other than the committed text.
# Exit 0 means no rule asked for is refused, though one may have no proof yet, 1 refused, 2 the check could not judge.
set -eu

ELAN_VERSION=4.5.0
# 1.8.0 is rebuilt in place upstream, so its hash changes; 1.7.4 stays as it is.
TLA_VERSION=1.7.4
TLA_SHA256=936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88
# What Lean's own library rests on. sorry and native_decide add others.
ALLOWED_AXIOMS="propext Classical.choice Quot.sound"

stop() { echo "proofs: $*" >&2; exit 2; }

began=$(date +%s)
if [ "${1:-}" = --fresh ]; then NEW_PROJECT_FRESH=yes; shift; fi
export NEW_PROJECT_FRESH="${NEW_PROJECT_FRESH:-}"

here=$(cd "$(dirname "$0")" && pwd)
script=$here/${0##*/}
plan() { sh "$here/plan-first.sh" "$1" "${NEW_PROJECT_PLAN:-}"; }
cd "$(git rev-parse --show-toplevel)" || stop "this is not a Git repository"
tools=${NEW_PROJECT_TOOLS:-${XDG_CACHE_HOME:-$HOME/.cache}/new-project}
# Git Bash on Windows also takes a path such as C:\cache.
case "$tools" in /* | [A-Za-z]:*) ;; *) tools=$PWD/$tools ;; esac
# macOS's mktemp ignores TMPDIR unless it is given a path, and a sandbox may allow no other temporary folder.
work=$(mktemp -d "${TMPDIR:-/tmp}/proofs.XXXXXX") || stop "cannot make a temporary folder in ${TMPDIR:-/tmp}"
work=$(cd "$work" && pwd)
running=""
# A shell that ends leaves the programs it started in the background running, such as TLC.
end_jobs() {
  [ -n "$running" ] || return 0
  # shellcheck disable=SC2046 # one argument for each process
  kill $(ps -A -o pid= -o ppid= | awk -v root=$$ '
    { parent[$1] = $2 }
    END { for (id in parent) { up = parent[id]; while (up != root && up in parent && up != parent[up]) up = parent[up]; if (up == root) print id } }') 2>/dev/null || true
}
trap 'end_jobs; rm -rf "$work"' EXIT
trap 'exit 2' HUP INT TERM

# Two checks may start at once on a new computer, so each fetches under a name of its own.
fetch() { # url sha256 file
  mkdir -p "$(dirname "$3")"
  curl -fsSL --retry 2 -o "$3.$$" "$1" || { why="could not download $1"; return 1; }
  # From standard input: for a file whose name holds a backslash, sha256sum puts one before the hash too.
  if command -v sha256sum >/dev/null; then sum=$(sha256sum <"$3.$$"); else sum=$(shasum -a 256 <"$3.$$"); fi
  [ "${sum%% *}" = "$2" ] || { rm -f "$3.$$"; why="$1 does not match its pinned hash"; return 1; }
  mv "$3.$$" "$3" || { why="could not write $3"; return 1; }
}

lean_ready=""
need_lean() {
  [ -z "$lean_ready" ] || return 0
  if ! command -v lake >/dev/null; then
    export ELAN_HOME="$tools/elan"
    PATH="$ELAN_HOME/bin:$PATH"
    if [ ! -x "$ELAN_HOME/bin/lake" ]; then
      case "$(uname -s)-$(uname -m)" in
        Linux-x86_64) build=x86_64-unknown-linux-gnu sum=797beeb1244d07a6887942f85b32b5c03339c5a69adbb24ffa6ca747eb6bd5e4 ;;
        Linux-aarch64) build=aarch64-unknown-linux-gnu sum=bcbd317af7c5b6a14c55cbaa601045f4bd2513ec36ae38cc0764bd894e270695 ;;
        Darwin-arm64) build=aarch64-apple-darwin sum=168e74a381e01c4d6d322f04dc72ab08fec416cbfb3aaa7805f209231f61acf6 ;;
        Darwin-x86_64) build=x86_64-apple-darwin sum=bc2d0b6e303237480fe03080469f758748775a3f84d84c979e6ecce0517f425e ;;
        *) why="no pinned Lean installer for this system; install elan and run the check again"; return 1 ;;
      esac
      fetch "https://github.com/leanprover/elan/releases/download/v$ELAN_VERSION/elan-$build.tar.gz" "$sum" "$work/elan.tar.gz" || return 1
      mkdir -p "$tools"
      { tar -xzf "$work/elan.tar.gz" -C "$work" &&
        ELAN_HOME="$ELAN_HOME.$$" "$work/elan-init" -y --no-modify-path --default-toolchain none; } >"$work/elan.log" 2>&1 ||
        { why="Lean's installer failed: $(tail -1 "$work/elan.log")"; return 1; }
      if [ -x "$ELAN_HOME/bin/lake" ]; then rm -rf "$ELAN_HOME.$$"
      else mv "$ELAN_HOME.$$" "$ELAN_HOME" || { why="could not write $ELAN_HOME"; return 1; }
      fi
    fi
  fi
  [ -f proofs/lean-toolchain ] || { why="proofs/lean-toolchain is missing, so no Lean version is pinned"; return 1; }
  (cd proofs && lake env true) >"$work/lake.log" 2>&1 || { why="Lean could not start: $(tail -1 "$work/lake.log")"; return 1; }
  # Reads the compiled proof as data. The project's own files are not run here, so nothing they
  # define can change what this prints.
  cat >"$work/Audit.lean" <<'LEAN'
import Lean
open Lean

partial def visit (env : Environment) (n : Name) : StateM (NameSet × Array Name) Unit := do
  if (← get).1.contains n then return
  modify fun (seen, found) => (seen.insert n, found)
  let some c := env.find? n | modify fun (seen, found) => (seen, found.push n)
  if c matches .axiomInfo _ then modify fun (seen, found) => (seen, found.push n)
  let mut used := c.type.getUsedConstants
  if let some v := c.value? (allowOpaque := true) then used := used ++ v.getUsedConstants
  if let .inductInfo i := c then used := used ++ i.ctors.toArray
  for m in used do visit env m

def main (args : List String) : IO UInt32 := do
  let rule := args[0]!.toName
  let allowed := args.tail.map String.toName
  let env ← importModules #[{ module := `Rules ++ rule }] {}
  let ours (n : Name) : Bool := match env.getModuleIdxFor? n with
    | some i => env.header.moduleNames[i.toNat]!.getRoot == `Rules
    | none => false
  -- Lean itself gives each type with two or more constructors a faster ctorIdx.
  let leansOwn (n other : Name) : Bool := (isCtorIdxCore? env n).isSome && other == n ++ `_impl
  let bad (why : String) : IO UInt32 := do IO.println s!"bad {why}"; return 1
  let some c := env.find? rule | bad s!"no theorem is named {rule}"
  unless c matches .thmInfo _ do return ← bad s!"{rule} is not a theorem"
  let (_, _, axioms) := (visit env rule).run ({}, #[])
  if axioms.contains ``sorryAx then return ← bad "the proof is unfinished (sorry)"
  let extra := axioms.filter (!allowed.contains ·)
  unless extra.isEmpty do return ← bad s!"it rests on {", ".intercalate (extra.toList.map toString)}, which nobody proved"
  unless c.type.getUsedConstants.any ours do
    return ← bad "its statement names none of the project's own definitions in proofs/Rules"
  for name in env.header.moduleNames, data in env.header.moduleData do
    if name.getRoot == `Rules then
      for n in data.constNames do
        if (Compiler.getImplementedBy? env n).any (!leansOwn n ·) || isExtern env n then
          return ← bad s!"{n} runs other code than the code that is proved"
  IO.println s!"ok {if axioms.isEmpty then "nothing" else ", ".intercalate (axioms.toList.map toString)}"
  return 0
LEAN
  lean_ready=yes
}

jar=""
need_tla() {
  [ -z "$jar" ] || return 0
  java -version >"$work/java.log" 2>&1 || { why="Java is missing; TLA+ needs Java 11 or newer"; return 1; }
  file=$tools/tla2tools-$TLA_VERSION.jar
  [ -f "$file" ] || fetch "https://github.com/tlaplus/tlaplus/releases/download/v$TLA_VERSION/tla2tools.jar" "$TLA_SHA256" "$file" || return 1
  # Each set of seen states in this TLC opens a port for TLC on other computers, which nothing here uses and
  # Claude Code's sandbox refuses on a Mac. This start of TLC gives it one that never opens. Java compiles it
  # on the way, which a Java without a compiler cannot, so there TLC starts as it is.
  cat >"$work/NoPort.java" <<'JAVA'
import java.io.IOException;
import java.net.ServerSocket;
import java.net.Socket;
import java.rmi.server.RMISocketFactory;
import java.util.concurrent.locks.LockSupport;

class NoPort {
  public static void main(String[] args) throws Exception {
    RMISocketFactory.setSocketFactory(new RMISocketFactory() {
      public Socket createSocket(String host, int port) throws IOException {
        throw new IOException("TLC runs on this computer alone");
      }
      public ServerSocket createServerSocket(int port) throws IOException {
        return new ServerSocket() {
          public Socket accept() { while (true) LockSupport.park(); }
        };
      }
    });
    tlc2.TLC.main(args);
  }
}
JAVA
  tlc=tlc2.TLC
  if java --list-modules 2>/dev/null | grep -q '^jdk\.compiler'; then tlc=$work/NoPort.java; fi
  jar=$file
}

# Each check sets said and succeeds, or sets why and fails. "set -e" is off inside them, since
# their caller asks how they ended, so a step that may fail says so itself.
lean_proof() {
  need_lean || return 1
  if ! (cd proofs && lake build "+Rules.$1") >"$work/build.log" 2>&1; then
    why="Lean refused it: $(grep -m1 'error:' "$work/build.log" || tail -1 "$work/build.log")"; return 1
  fi
  # shellcheck disable=SC2086 # one argument for each axiom
  verdict=$(cd proofs && lake env lean --run "$work/Audit.lean" "$1" $ALLOWED_AXIOMS 2>"$work/audit.log") && code=0 || code=$?
  case "$code $verdict" in
    "0 ok "*) said="proved for every input, resting on ${verdict#ok }" ;;
    "1 bad "*) why=${verdict#bad }; return 1 ;;
    *) why="the proof could not be read: $(tail -1 "$work/audit.log")"; return 1 ;;
  esac
  # Lean lets a file add a statement its kernel never saw, so the kernel reads the result again.
  (cd proofs && lake env leanchecker "Rules.$1") >"$work/kernel.log" 2>&1 || {
    why="Lean's kernel refused the compiled proof: $(tail -1 "$work/kernel.log")"; return 1; }
}

# The folder of the compiled proof, when it is not the project's own.
lean_lib=""
lean_cases() {
  for part in txt lean sh; do
    [ -f "proofs/cases/$1.$part" ] || { why="proofs/cases/$1.$part is missing, so nothing ties the proof to the shipped program"; return 1; }
  done
  grep -q "^import Rules\\.$1[[:space:]]*\$" "proofs/cases/$1.lean" || { why="proofs/cases/$1.lean does not import Rules.$1, so it runs other code than the proof"; return 1; }
  tr -d '\r' <"proofs/cases/$1.txt" | grep -v '^[[:space:]]*$' >"$work/cases" || { why="proofs/cases/$1.txt holds no case"; return 1; }
  (cd proofs && lake env ${lean_lib:+env "LEAN_PATH=$lean_lib"} lean --run "cases/$1.lean") <"$work/cases" >"$work/lean.raw" 2>"$work/lean.err" || {
    why="proofs/cases/$1.lean failed: $(cat "$work/lean.err" "$work/lean.raw" | head -1)"; return 1; }
  sh "proofs/cases/$1.sh" <"$work/cases" >"$work/program.raw" 2>"$work/program.err" || { why="proofs/cases/$1.sh failed: $(tail -1 "$work/program.err")"; return 1; }
  # Also ends the last line where a program did not.
  for side in lean program; do awk '{ gsub(/\r/, ""); print }' "$work/$side.raw" >"$work/$side.out"; done
  count=$(awk 'END { print NR }' "$work/cases")
  for side in lean program; do
    lines=$(awk 'END { print NR }' "$work/$side.out")
    [ "$lines" = "$count" ] || { why="$count cases went in and the $side side gave $lines answers"; return 1; }
  done
  [ "$(sort -u "$work/lean.out" | awk 'END { print NR }')" -gt 1 ] || { why="every case has the same answer, so the cases show nothing"; return 1; }
  cmp -s "$work/lean.out" "$work/program.out" && { said="$said; $count cases agree with the shipped program"; return 0; }
  why=$(awk -v lean="$work/lean.out" -v program="$work/program.out" '
    { getline a <lean; getline b <program
      if (a != b) { print "case \"" $0 "\": Lean says \"" a "\", the shipped program says \"" b "\""; exit } }' "$work/cases")
  return 1
}

# TLC unpacks its own modules into Java's temporary folder and deletes them when it ends, so runs
# that share the folder take them from each other.
run_tlc() { # config, log
  rm -rf "$work/tla"; mkdir "$work/tla"
  cp proofs/tla/*.tla "$work/tla/"; cp "proofs/tla/$1" "$work/tla/run.cfg"
  (cd "$work/tla" && java -XX:+UseParallelGC -Djava.io.tmpdir="$work" -cp "$jar" "$tlc" -workers auto -metadir "$work/tla/states" -config run.cfg "$spec") >"$2" 2>&1
}

tla_proof() {
  spec=$(sed -n 's/^\\\*[[:space:]]*Spec:[[:space:]]*\([A-Za-z0-9_]*\.tla\)[[:space:]]*$/\1/p' "proofs/tla/$1.cfg" | head -1)
  spec=${spec:-$1.tla}
  [ -f "proofs/tla/$spec" ] || { why="proofs/tla/$spec is missing"; return 1; }
  for config in "$1.cfg" "$1.broken.cfg"; do
    [ -f "proofs/tla/$config" ] || { why="proofs/tla/$config is missing, so nothing shows the check can fail"; return 1; }
    awk -v rule="$1" '
      { sub(/\\\*.*/, "") }
      /^[A-Z]/ { on = ($1 ~ /^(INVARIANTS?|PROPERTY|PROPERTIES)$/); $1 = on ? "" : $1 }
      on { for (i = 1; i <= NF; i++) if ($i == rule) found = 1 }
      END { exit !found }' "proofs/tla/$config" || { why="proofs/tla/$config does not check $1"; return 1; }
  done
  need_tla || return 1
  run_tlc "$1.cfg" "$work/good.log" && code=0 || code=$?
  states=$(sed -n 's/.* \([0-9][0-9]*\) distinct states found, 0 states left on queue.*/\1/p' "$work/good.log" | tail -1)
  if [ "$code" != 0 ] || ! grep -q 'Model checking completed. No error has been found' "$work/good.log" || [ -z "$states" ]; then
    if grep -q 'Listen failed on port' "$work/good.log"; then
      why="TLC could not start: it opens a local port, and this session's sandbox or system refuses that. The spec was not checked. Install a full JDK, version 11 or newer, with which this check needs no port. Or, in Claude Code's sandbox, the owner can set sandbox.network.allowLocalBinding to true in their settings"
    else why="TLC refused it: $(grep -m1 '^Error' "$work/good.log" || tail -1 "$work/good.log")"
    fi
    return 1
  fi
  [ "$states" -gt 1 ] || { why="the spec has one state, so nothing ever happens in it"; return 1; }
  run_tlc "$1.broken.cfg" "$work/broken.log" || true
  grep -qE "^Error: (Invariant|Action property|Temporal property) $1 is violated|^Error: Temporal properties were violated" "$work/broken.log" || {
    why="the broken setup did not break $1, so the check may be unable to fail: $(grep -m1 -E '^Error|No error' "$work/broken.log" || tail -1 "$work/broken.log")"; return 1; }
  said="no order of events breaks it, in all $states states of the spec, and the broken setup fails"
}

tla_replay() {
  [ -f "proofs/cases/$1.sh" ] || { why="proofs/cases/$1.sh is missing, so nothing replays the broken order on the shipped code"; return 1; }
  sh "proofs/cases/$1.sh" >"$work/replay.log" 2>&1 || { why="the shipped code failed the replay: $(tail -1 "$work/replay.log")"; return 1; }
  said="$said; the shipped code passes the replay"
}

# The rule in its formal words, for a reader to hold beside the plain ones.
formal() {
  if [ "$2" = Lean ]; then
    awk -v rule="$1" '$1 == "theorem" && ($2 == rule || $2 == rule ":") { on = 1 }
      on { at = index($0, ":= by"); if (!at && /:=[ \t]*$/) at = index($0, ":="); if (at) { print substr($0, 1, at - 1); exit } print }' "proofs/Rules/$1.lean"
  else
    cat proofs/tla/*.tla | awk -v rule="$1" '$1 == rule && $2 == "==" { on = 1 } on && /^[ \t]*$/ { exit } on'
  fi 2>/dev/null | tr -d '\r'
}

rules=$(plan rules) || exit 2
due=$(plan due) || exit 2
pieces=$(plan pieces) || exit 2

refused=""; proved=""
for file in proofs/Rules/R[0-9]*.lean proofs/tla/R[0-9]*.cfg; do
  [ -f "$file" ] || continue
  rule=${file##*/}; rule=${rule%%.*}
  printf '%s\n' "$rules" | cut -f 1 | grep -qx "$rule" || { echo "Refused: $file proves $rule, which the design does not list."; refused=yes; }
done

# Ahead of every "ok" below, so a word that names no rule never ends in a pass.
for rule in "$@"; do
  # A rule is R and digits. grep would read anything else as a pattern, or as one name a line.
  case "$rule" in "" | *[!R0-9]*) stop "the design lists no rule $rule" ;; esac
  printf '%s\n' "$rules" | cut -f 1 | grep -qx "$rule" || stop "the design lists no rule $rule"
done

case "$rules" in
  "") [ -n "$refused" ] || echo "ok: the design lists no rules yet."; [ -z "$refused" ] || exit 1; exit 0 ;;
  none*) [ -n "$refused" ] || echo "ok: no rule to prove. $(printf '%s' "$rules" | cut -f 3)"; [ -z "$refused" ] || exit 1; exit 0 ;;
esac

# Ahead of each clean-up in proofs/.lake, which through a link would delete files that are not the check's. A linked
# .lake goes itself, and Lake makes a folder in its place. A linked proofs folder cannot go, since it holds the proofs.
own_lake() {
  [ -d proofs ] || return 0
  case "$(cd proofs && pwd -P)/" in
    "$(pwd -P)"/*) ;;
    *) stop "proofs leads out of the project, and the check deletes no build there. Put the proofs in the project" ;;
  esac
  [ -L proofs/.lake ] || return 0
  rm -f proofs/.lake || stop "cannot remove the link proofs/.lake"
  echo "proofs/.lake was a link. The check removed the link and left what it led to as it was."
}

# proofs/setup.sh can write a proof that the commit lacks: as a new file, behind a link, or compiled, since Lake
# trusts a note beside a compiled file for the text it came from. What it installs for the program stays.
if [ -n "${NEW_PROJECT_PLAN:-}" ]; then
  own_lake
  for made in proofs/.lake/*; do
    [ "$made" = proofs/.lake/packages ] || rm -rf "$made"
  done
  {
    for file in proofs/lean-toolchain proofs/lakefile.toml proofs/lakefile.lean \
      $(printf '%s\n' "$rules" | awk -F '\t' '{ file = "proofs/cases/" $1; print file ".txt", file ".lean", file ".sh" }'); do
      [ ! -e "$file" ] || echo "$file"
    done
    for folder in proofs/Rules proofs/tla; do
      [ ! -d "$folder" ] || find -L "$folder" ! -type d \( -iname '*.lean' -o -iname '*.tla' -o -iname '*.cfg' \) ||
        stop "cannot list $folder"
    done
  } >"$work/used"
  : >"$work/held"
  while IFS= read -r file; do
    # Git follows a link only as far as the commit goes, and prints other words for one that leads out of it.
    held=$(printf '%s\n' "$NEW_PROJECT_PLAN:$file" | git cat-file --batch-check='%(objecttype) %(objectname)' --follow-symlinks | head -1)
    case "$held" in
      "blob "*) printf '%s\t%s\n' "${held#blob }" "$file" >>"$work/held" ;;
      *) echo "Refused: the commit does not hold $file, so what is there now proves nothing. Commit it."; refused=yes ;;
    esac
  done <"$work/used"
  # A case can call any file beside it. A link is left out, since Git writes its text as it is.
  git ls-tree -r "$NEW_PROJECT_PLAN" proofs/ >"$work/tree" || stop "cannot list the proof files of the commit"
  sed -n 's/^100[0-7]* blob //p' "$work/tree" | sort -u - "$work/held" -o "$work/held"
  # Git reads a name back in the quotes it printed it in. It ends at a file it cannot read, and the rest then has no hash.
  cut -f 2- "$work/held" | git hash-object --no-filters --stdin-paths >"$work/here" 2>/dev/null || true
  awk -F '\t' -v here="$work/here" '
    (getline hash <here) <= 0 { print "Refused: the commit holds " $2 ", and it cannot be read here."; exit }
    hash != $1 { print "Refused: " $2 " is here with other text than the commit holds, so it proves nothing. Undo the edit, or the Git attribute or setting that changes it, such as ident, an encoding or line ends." }
  ' "$work/held" >"$work/other" || stop "cannot compare the proof files with the commit"
  [ ! -s "$work/other" ] || { cat "$work/other"; refused=yes; }
  [ -z "$refused" ] || exit 1
fi

base=$work
saved=$tools/saved
# On a server a pull request's proofs/setup.sh runs before the check, and could write a saved proof. So none is used.
CI=${CI:-}
sums() { if command -v sha256sum >/dev/null; then sha256sum "$@"; else shasum -a 256 "$@"; fi; }

# What a proof depends on besides its files. A line it cannot read fails it, and then nothing is reused.
settings() { # tool
  echo "project $project" && uname -sm && sums <"$script" || return 1
  if [ "$1" = Lean ]; then
    command -v lake && (cd proofs && lake --version && lake env lean --version) || return 1
    vars='LEAN|LAKE|ELAN'
  else
    command -v java && java -version 2>&1 && sums <"$jar" && echo "${tlc##*/}" || return 1
    vars='JAVA|_JAVA|JDK|CLASSPATH'
  fi
  env | LC_ALL=C grep -E "^($vars|LD_|DYLD_|LANG|LC_)" | LC_ALL=C sort
}

# Both copy what a rule's proof reads into a folder of its own, where the proof then runs. So a file they miss stops
# the proof, and never goes unseen into a saved one.
tla_files() { # rule, folder
  mkdir -p "$2/proofs/tla"
  rule=$1; to=$2/proofs/tla
  set --
  for file in proofs/tla/*.tla "proofs/tla/$rule.cfg" "proofs/tla/$rule.broken.cfg"; do [ ! -f "$file" ] || set -- "$@" "$file"; done
  # A module is read when a file that is read holds its name, in a comment too.
  awk -v rule="$rule" '
    FNR == 1 { file = FILENAME; sub(/.*\//, "", file); path[file] = FILENAME }
    { gsub(/[^A-Za-z0-9_]+/, " "); for (i = 1; i <= NF; i++) if (!((file, $i) in seen)) { seen[file, $i]; says[file] = says[file] " " $i } }
    END {
      count = split(rule ".cfg " rule ".broken.cfg " rule ".tla", todo, " ")
      for (at = 1; at <= count; at++) {
        if (!(todo[at] in path) || done[todo[at]]++) continue
        print path[todo[at]]
        words = split(says[todo[at]], word, " ")
        for (i = 1; i <= words; i++) todo[++count] = word[i] ".tla"
      }
    }' "$@" >"$base/files"
  while IFS= read -r file; do cp "$file" "$to/" || return 1; done <"$base/files"
}

# Sets doubt when the proof can read more than the files copied. It then runs in the project itself, each time.
lean_files() { # rule, folder
  doubt=""
  [ ! -e proofs/lakefile.lean ] || { doubt="proofs/lakefile.lean is a program"; return 0; }
  mkdir -p "$2/proofs/Rules"
  for file in proofs/lean-toolchain proofs/lakefile.toml proofs/lake-manifest.json; do
    [ ! -f "$file" ] || cp "$file" "$2/proofs/" || return 1
  done
  [ -f "$2/proofs/lakefile.toml" ] || { doubt="proofs/lakefile.toml is missing"; return 0; }
  ! grep -qvE '^[[:space:]]*(#.*)?$|^\[\[lean_lib\]\][[:space:]]*$|^(name|version|defaultTargets|globs)[[:space:]]*=' "$2/proofs/lakefile.toml" ||
    { doubt="proofs/lakefile.toml sets more than the names of its libraries"; return 0; }
  [ ! -f "$2/proofs/lake-manifest.json" ] || tr -d ' \r\n' <"$2/proofs/lake-manifest.json" | grep -q '"packages":\[\]' ||
    { doubt="the project uses Lean packages"; return 0; }
  todo=$1; seen=" "
  while [ -n "$todo" ]; do
    module=${todo%% *}; todo=${todo#"$module"}; todo=${todo# }
    case "$seen" in *" $module "*) continue ;; esac
    seen="$seen$module "
    file=proofs/Rules/$(printf '%s' "$module" | tr . /).lean
    [ -f "$file" ] || { doubt="$file is missing"; return 0; }
    mkdir -p "$(dirname "$2/$file")"; cp "$file" "$2/$file" || return 1
    # Lean runs these while it reads the proof, and what they run may read any file.
    ! grep -qE '(^|[^A-Za-z0-9_])(#eval|include_str|include_bytes|run_cmd|run_elab|run_meta|run_tac|by_elab|elab|elab_rules|initialize|builtin_initialize|unsafe|IO)([^A-Za-z0-9_]|$)|«' "$2/$file" ||
      { doubt="$file can run a program while Lean reads it"; return 0; }
    ! { grep -E '(^|[^A-Za-z0-9_])import([^A-Za-z0-9_]|$)' "$2/$file" |
      grep -qvE '^import (Rules\.[A-Za-z0-9_]+|Init|Std)(\.[A-Za-z0-9_]+)*[[:space:]]*$'; } ||
      { doubt="$file uses the word import in a way that this check cannot follow"; return 0; }
    todo="$todo${todo:+ }$(sed -n 's/^import Rules\.\([A-Za-z0-9_.]*\)[[:space:]]*$/\1/p' "$2/$file" | tr '\n' ' ')"
    todo=${todo% }
  done
}

inputs() { # rule, tool, folder
  echo "rule $1 $2" && cat "$base/settings.$2" || return 1
  # shellcheck disable=SC2046 # one argument for each file, and no name here holds a space
  (cd "$3" && sums $(find proofs -type f | LC_ALL=C sort))
}

# shellcheck disable=SC2046 # one argument for each file, and a name that holds a space is no file of a saved proof
contents() { (cd "$1" && sums $(find . ! -type d ! -path ./sum | LC_ALL=C sort)); }

entry_of() { sum=$(sums <"$1/inputs") && entry=$saved/${sum%% *}; }

# A copy is judged and used, since another check may replace the saved one meanwhile.
reuse() { # folder of the rule
  [ -z "$NEW_PROJECT_FRESH$CI" ] && entry_of "$1" && [ -d "$entry" ] || return 1
  if cp -R "$entry" "$1/saved" 2>/dev/null && contents "$1/saved" >"$1/sum" 2>/dev/null && cmp -s "$1/sum" "$1/saved/sum" &&
    cmp -s "$1/inputs" "$1/saved/inputs" && [ -s "$1/saved/said" ]; then
    touch "$entry" 2>/dev/null || true
    return 0
  fi
  rm -rf "$1/saved"
  return 1
}

# Moved into place whole, so a check that is stopped here leaves nothing that reads as a saved proof.
save() { # rule, tool, folder of the rule
  settings "$2" 2>/dev/null | cmp -s - "$base/settings.$2" && entry_of "$3" || return 1
  new=$saved/new.$1.$$
  mkdir -p "$saved" && rm -rf "$new" && mkdir "$new" && cp "$3/inputs" "$new/inputs" && printf '%s' "$said" >"$new/said" || return 1
  if [ "$2" = Lean ]; then cp -R "$3/proofs/.lake/build/lib/lean" "$new/lib" || return 1; fi
  contents "$new" >"$new/sum" && rm -rf "$entry" && mv "$new" "$entry" || return 1
  # Another check that saved the same proof in between has its folder there, and mv then puts this one inside it.
  rm -rf "$entry/new.$1.$$"
}

# One part of a rule's check: its proof, or its cases on the shipped program. It leaves what it says in <part>.ok or
# <part>.no, and a part that leaves neither did not pass.
part() { # proof or cases, rule, tool
  own=$base/$2
  work=$own/$1
  mkdir "$work"
  why=""; said=""; doubt=$(cat "$own/doubt")
  if [ "$1" = proof ]; then
    if [ "$3" = Lean ]; then
      [ ! -f "$base/Audit.lean" ] || cp "$base/Audit.lean" "$work/"
      [ -n "$doubt" ] || cd "$own" || return 1
      lean_proof "$2" && passed=yes || passed=""
    else
      cd "$own" || return 1
      tla_proof "$2" && passed=yes || passed=""
    fi
    if [ -n "$passed" ] && [ -z "$doubt$CI" ]; then save "$2" "$3" "$own" 2>/dev/null || echo "it could not be saved" >"$own/unsaved"; fi
  elif [ "$3" = Lean ]; then
    if [ -d "$own/saved" ]; then lean_lib=$own/saved/lib
    elif [ -z "$doubt" ]; then lean_lib=$own/proofs/.lake/build/lib/lean; fi
    lean_cases "$2" && passed=yes || passed=""
  else tla_replay "$2" && passed=yes || passed=""
  fi
  if [ -n "$passed" ]; then printf '%s' "$said" >"$own/$1.ok"; else printf '%s' "$why" >"$own/$1.no"; fi
}

start() { # proof or cases, rule, tool
  (
    from=$(date +%s)
    (part "$@") >"$base/$2/$1.log" 2>&1 </dev/null || true
    took=$(($(date +%s) - from))
    # The last run's time sets the order of the next, and nothing else.
    if [ -z "$CI" ] && [ -f "$base/$2/$1.ok" ]; then { mkdir -p "$tools/times" && echo "$took" >"$tools/times/$(cat "$base/$2/id").$1"; } 2>/dev/null || true; fi
    { echo "$took" >"$base/$2/$1.took"; } 2>/dev/null || true
    rm -f "$base/$2/$1.open"
  ) &
}

expected() { # proof or cases, rule, tool, seconds when it never ran
  last=$(cat "$tools/times/$(cat "$base/$2/id").$1" 2>/dev/null) || last=""
  case "$last" in "" | *[!0-9]*) last=$4 ;; esac
  echo "$last $1:$2:$3"
}

seconds() { cat "$1.took" 2>/dev/null || echo "?"; }

# Says how a rule ended, once each of its parts has.
report() { # rule
  own=$base/$1
  [ ! -f "$own/result" ] || return 0
  tool=$(cat "$own/tool")
  if [ -d "$own/saved" ]; then spent="proof reused"
  elif [ ! -f "$own/proof.open" ]; then spent="proof ran in $(seconds "$own/proof") s"
  else return 0
  fi
  if [ -s "$own/doubt" ]; then spent="$spent, as each time: $(cat "$own/doubt")"
  elif [ -f "$own/unsaved" ]; then spent="$spent, and $(cat "$own/unsaved")"; fi
  result=REFUSED
  if [ ! -f "$own/proof.ok" ]; then
    said=$(cat "$own/proof.no" 2>/dev/null) || said=""
  elif [ ! -f "$own/wants" ]; then
    result=ok
    if [ "$tool" = Lean ]; then said="$(cat "$own/proof.ok"); not tied to the shipped program yet"
    else said="$(cat "$own/proof.ok"); not replayed on the shipped code yet"; fi
  elif [ ! -f "$own/cases.open" ]; then
    spent="$spent; cases ran in $(seconds "$own/cases") s"
    if [ -f "$own/cases.ok" ]; then result=ok; said="$(cat "$own/proof.ok")$(cat "$own/cases.ok")"
    else said=$(cat "$own/cases.no" 2>/dev/null) || said=""; fi
  else return 0
  fi
  conclude "$1" "$tool" "$result" "${said:-"the check stopped before it showed anything"}" " [$spent]"
}

# While parts run, this shell itself sends no output to a file. When a part ends just as dash puts the output back, dash
# leaves it at that file, and each later verdict is lost there. A shell of its own has no part that ends.
conclude() { # rule, tool, result, what it says, seconds
  printf '%-8s %-4s %-4s  %s%s\n' "$3" "$1" "$2" "$4" "$5"
  (printf '%s\n' "$4$5" >"$base/$1/says"; printf '%s\n' "$3" >"$base/$1/result")
}

printf '%s\n' "$rules" | while IFS='	' read -r rule tool words; do
  if [ $# -gt 0 ]; then case " $* " in *" $rule "*) ;; *) continue ;; esac; fi
  printf '%s\t%s\t%s\n' "$rule" "$tool" "$words"
done >"$base/rules"
source_of() { if [ "$2" = Lean ]; then echo "proofs/Rules/$1.lean"; else echo "proofs/tla/$1.cfg"; fi; }

# The tools are made ready once, ahead of the parts that run at once. A tool that cannot be is each such rule's refusal.
while IFS='	' read -r rule tool words <&3; do
  [ -f "$(source_of "$rule" "$tool")" ] && [ ! -f "$base/settings.$tool" ] || continue
  if [ "$tool" = Lean ]; then need_lean || { lean_why=$why; need_lean() { why=$lean_why; return 1; }; }
  else need_tla || { tla_why=$why; need_tla() { why=$tla_why; return 1; }; }
  fi
  : >"$base/settings.$tool"
done 3<"$base/rules"
if project=$(cd "$(git rev-parse --git-common-dir)" && pwd -P); then
  for tool in Lean TLA+; do
    [ ! -f "$base/settings.$tool" ] || settings "$tool" >"$base/settings.$tool" 2>/dev/null || rm -f "$base/settings.$tool"
  done
else rm -f "$base"/settings.*
fi
# Nobody asks for a proof that no check used for a month.
[ ! -d "$saved" ] || find "$saved" -mindepth 1 -maxdepth 1 -mtime +30 -exec rm -rf {} + 2>/dev/null || true

if [ -n "$NEW_PROJECT_FRESH" ]; then own_lake; rm -rf proofs/.lake/build; fi
: >"$base/parts"
ran=0; reused=0
while IFS='	' read -r rule tool words <&3; do
  own=$base/$rule
  mkdir "$own"
  # A part removes its own when it ends. In a full folder it could make no file to say so.
  : >"$own/proof.open"; : >"$own/cases.open"
  printf '%s\n' "$tool" >"$own/tool"; : >"$own/doubt"
  sum=$(printf '%s\n' "$rule $tool $words" | sums); echo "${sum%% *}" >"$own/id"
  piece=$(printf '%s\n' "$due" | awk -F '\t' -v rule="$rule" '$1 == rule { print $2; exit }')
  source=$(source_of "$rule" "$tool")
  if [ ! -f "$source" ]; then
    if [ -n "$piece" ]; then conclude "$rule" "$tool" REFUSED "$source is missing, and piece $piece is marked done" ""
    else
      later=$(printf '%s\n' "$pieces" | awk -F '\t' -v rule="$rule" '("," $3 ",") ~ ("," rule ",") { print $1; exit }')
      conclude "$rule" "$tool" later "not proved yet${later:+; piece $later has to}" ""
    fi
    continue
  fi
  if [ -n "$piece" ] || [ -f "proofs/cases/$rule.sh" ]; then
    : >"$own/wants"
    expected cases "$rule" "$tool" 20 >>"$base/parts"
  fi
  if [ "$tool" = Lean ]; then lean_files "$rule" "$own" || doubt="a file of the proof could not be copied"
  else doubt=""; (tla_files "$rule" "$own") || stop "the files of $rule could not be copied"
  fi
  printf '%s' "$doubt" >"$own/doubt"
  # Without the whole list there is nothing to look a saved proof up by, or to save this one under.
  if [ -n "$doubt" ] || ! inputs "$rule" "$tool" "$own" >"$own/inputs" 2>/dev/null; then rm -f "$own/inputs"; fi
  if [ -f "$own/inputs" ] && reuse "$own"; then
    cp "$own/saved/said" "$own/proof.ok"
    reused=$((reused + 1))
    report "$rule"
  else
    ran=$((ran + 1))
    expected proof "$rule" "$tool" 30 >>"$base/parts"
  fi
done 3<"$base/rules"

# In megabytes, as measured on a project's proofs and replays.
proof_memory=2300 cases_memory=600
half_memory=$({ sysctl -n hw.memsize || awk '$1 == "MemTotal:" { print $2 * 1024 }' /proc/meminfo; } 2>/dev/null | awk 'NR == 1 { print int($1 / 2097152) }') || half_memory=""
processors=$(getconf _NPROCESSORS_ONLN 2>/dev/null) || processors=1
: "${half_memory:=0}"

# One part always runs, however small the computer is. A part that is too big for what is free holds back those after
# it, or the short ones would keep it waiting to the end.
waiting=$(sort -rn "$base/parts" | awk '{ print $2 }')
used=0; count=0; lake=""
while [ -n "$waiting$running" ]; do
  still=""
  for job in $running; do
    process=${job##*:}; job=${job%:*}
    kind=${job%%:*}; rule=${job#*:}; rule=${rule%:*}
    if [ -f "$base/$rule/$kind.open" ]; then
      if kill -0 "$process" 2>/dev/null; then still="$still $job:$process"; continue; fi
      # Asked again, since it may have ended between the two questions.
      [ ! -f "$base/$rule/$kind.open" ] || stop "a part of $rule's check was stopped before it ended"
    fi
    count=$((count - 1))
    if [ "$kind" = proof ]; then used=$((used - proof_memory)); else used=$((used - cases_memory)); fi
    [ "$lake" != "$job" ] || lake=""
    report "$rule"
  done
  running=$still
  left=""; full=""
  for job in $waiting; do
    if [ -n "$full" ]; then left="$left $job"; continue; fi
    kind=${job%%:*}; tool=${job##*:}; rule=${job#*:}; rule=${rule%:*}
    # The proof failed, so its cases show nothing more.
    if [ "$kind" = cases ] && [ ! -f "$base/$rule/proof.open" ] && [ ! -f "$base/$rule/proof.ok" ]; then continue; fi
    if [ "$kind" = proof ]; then needs=$proof_memory; else needs=$cases_memory; fi
    if [ "$kind" = cases ] && [ "$tool" = Lean ] && [ ! -f "$base/$rule/proof.ok" ]; then left="$left $job"; continue; fi
    # Lake's builds in one folder write over each other.
    if [ "$kind" = proof ] && [ -s "$base/$rule/doubt" ] && [ -n "$lake" ]; then left="$left $job"; continue; fi
    if [ "$count" -gt 0 ] && { [ "$count" -ge "$processors" ] || [ $((used + needs)) -gt "$half_memory" ]; }; then full=yes; fi
    if [ -n "$full" ]; then left="$left $job"; continue; fi
    [ ! -s "$base/$rule/doubt" ] || [ "$kind" != proof ] || lake=$job
    start "$kind" "$rule" "$tool"
    running="$running $job:$!"; count=$((count + 1)); used=$((used + needs))
  done
  waiting=$left
  [ -z "$running" ] || sleep 0.2
done
wait

summary=${GITHUB_STEP_SUMMARY:-/dev/null}
printf '## Proofs\n\nNo tool can tell whether a rule says what you meant. Hold the plain words beside the formal ones.\n' >>"$summary"
proved=""
while IFS='	' read -r rule tool words <&3; do
  # Only a rule that says it passed does.
  result=$(cat "$base/$rule/result" 2>/dev/null) || conclude "$rule" "$tool" "${result:=REFUSED}" "the check stopped before it showed anything" ""
  case "$result" in ok) proved=yes ;; later) ;; *) refused=yes ;; esac
  source=$(source_of "$rule" "$tool")
  {
    printf '\n### %s: %s\n\n%s, %s: %s\n' "$rule" "$words" "$result" "$tool" "$(cat "$base/$rule/says")"
    # Tildes, since a rule may hold backquotes.
    if [ -f "$source" ]; then printf '\n~~~~\n%s\n~~~~\n' "$(formal "$rule" "$tool")"; fi
  } >>"$summary"
done 3<"$base/rules"

[ $((ran + reused)) = 0 ] || echo "Rules checked: $((ran + reused)) in $(($(date +%s) - began)) s. Proofs run: $ran, reused: $reused."
if [ -n "$refused" ]; then echo "Refused: a piece is not done while one of its rules is unproved."; exit 1; fi
if [ -n "$proved" ]; then echo "ok: every proof asked for holds."
else echo "No proof is due yet, so no rule was checked."
fi
