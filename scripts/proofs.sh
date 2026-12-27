#!/bin/sh
# The proof check of the new-project skill: runs every proof the design's rules have, and refuses
# a rule whose piece is marked done while its proof is missing, unfinished or failing.
#
#   proofs.sh [rule]...    check every rule, or only the ones named
#
# A Lean rule R1 has proofs/Rules/R1.lean with "theorem R1", and once its piece is done
# proofs/cases/R1.txt (one case a line), R1.lean and R1.sh, which answer each case with one line.
# A TLA+ rule R2 has proofs/tla/R2.cfg and R2.broken.cfg, and once its piece is done
# proofs/cases/R2.sh, which replays the broken order on the shipped code.
#
# Needs Git, curl and, for TLA+, Java 11 or newer. Lean and the TLA+ tools are fetched once into
# NEW_PROJECT_TOOLS, by default ~/.cache/new-project, and checked against the hashes below.
# NEW_PROJECT_PLAN names the commit to judge: the rules and pieces are read from it, and it has to hold every proof.
# Without it they are read from the files here, which a .gitattributes file can make other than the committed text.
# Exit 0 means no rule asked for is refused, though one may have no proof yet, 1 refused, 2 the check could not judge.
set -eu

ELAN_VERSION=4.5.0
# 1.8.0 is rebuilt in place upstream, so its hash changes; 1.7.4 stays as it is.
TLA_VERSION=1.7.4
TLA_SHA256=936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88
# What Lean's own library rests on. sorry and native_decide add others.
ALLOWED_AXIOMS="propext Classical.choice Quot.sound"

stop() { echo "proofs: $*" >&2; exit 2; }

here=$(cd "$(dirname "$0")" && pwd)
plan() { sh "$here/plan-first.sh" "$1" "${NEW_PROJECT_PLAN:-}"; }
cd "$(git rev-parse --show-toplevel)" || stop "this is not a Git repository"
tools=${NEW_PROJECT_TOOLS:-${XDG_CACHE_HOME:-$HOME/.cache}/new-project}
# macOS's mktemp ignores TMPDIR unless it is given a path, and a sandbox may allow no other temporary folder.
work=$(mktemp -d "${TMPDIR:-/tmp}/proofs.XXXXXX") || stop "cannot make a temporary folder in ${TMPDIR:-/tmp}"
trap 'rm -rf "$work"' EXIT
trap 'exit 2' HUP INT TERM

# Two checks may start at once on a new computer, so each fetches under a name of its own.
fetch() { # url sha256 file
  mkdir -p "$(dirname "$3")"
  curl -fsSL --retry 2 -o "$3.$$" "$1" || { why="could not download $1"; return 1; }
  if command -v sha256sum >/dev/null; then sum=$(sha256sum "$3.$$"); else sum=$(shasum -a 256 "$3.$$"); fi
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

lean_cases() {
  for part in txt lean sh; do
    [ -f "proofs/cases/$1.$part" ] || { why="proofs/cases/$1.$part is missing, so nothing ties the proof to the shipped program"; return 1; }
  done
  grep -q "^import Rules\\.$1[[:space:]]*\$" "proofs/cases/$1.lean" || { why="proofs/cases/$1.lean does not import Rules.$1, so it runs other code than the proof"; return 1; }
  tr -d '\r' <"proofs/cases/$1.txt" | grep -v '^[[:space:]]*$' >"$work/cases" || { why="proofs/cases/$1.txt holds no case"; return 1; }
  (cd proofs && lake env lean --run "cases/$1.lean") <"$work/cases" >"$work/lean.raw" 2>"$work/lean.err" || {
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

# proofs/setup.sh can write a proof that the commit lacks: as a new file, behind a link, or compiled, since Lake
# trusts a note beside a compiled file for the text it came from. What it installs for the program stays.
if [ -n "${NEW_PROJECT_PLAN:-}" ]; then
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
  while IFS= read -r file; do
    # Git follows a link only as far as the commit goes, and prints other words for one that leads out of it.
    held=$(printf '%s\n' "$NEW_PROJECT_PLAN:$file" | git cat-file --batch-check='%(objecttype)' --follow-symlinks | head -1)
    [ "$held" = blob ] || { echo "Refused: the commit does not hold $file, so what is there now proves nothing. Commit it."; refused=yes; }
  done <"$work/used"
  [ -z "$refused" ] || exit 1
fi

summary=${GITHUB_STEP_SUMMARY:-/dev/null}
printf '## Proofs\n\nNo tool can tell whether a rule says what you meant. Hold the plain words beside the formal ones.\n' >>"$summary"
printf '%s\n' "$rules" >"$work/rules"
while IFS='	' read -r rule tool words <&3; do
  if [ $# -gt 0 ]; then case " $* " in *" $rule "*) ;; *) continue ;; esac; fi
  piece=$(printf '%s\n' "$due" | awk -F '\t' -v rule="$rule" '$1 == rule { print $2; exit }')
  if [ "$tool" = Lean ]; then source=proofs/Rules/$rule.lean; else source=proofs/tla/$rule.cfg; fi
  # Only a check that succeeded makes a rule ok. A step that failed without a word does not.
  why=""; said=""; result=REFUSED
  if [ ! -f "$source" ]; then
    if [ -n "$piece" ]; then why="$source is missing, and piece $piece is marked done"
    else
      later=$(printf '%s\n' "$pieces" | awk -F '\t' -v rule="$rule" '("," $3 ",") ~ ("," rule ",") { print $1; exit }')
      result=later; said="not proved yet${later:+; piece $later has to}"
    fi
  elif [ "$tool" = Lean ]; then
    if lean_proof "$rule"; then
      if [ -n "$piece" ] || [ -f "proofs/cases/$rule.sh" ]; then if lean_cases "$rule"; then result=ok; fi
      else result=ok; said="$said; not tied to the shipped program yet"; fi
    fi
  elif tla_proof "$rule"; then
    if [ -n "$piece" ] || [ -f "proofs/cases/$rule.sh" ]; then if tla_replay "$rule"; then result=ok; fi
    else result=ok; said="$said; not replayed on the shipped code yet"; fi
  fi
  [ "$result" != ok ] || proved=yes
  if [ "$result" = REFUSED ]; then said=${why:-"the check stopped before it showed anything"}; refused=yes; fi
  printf '%-8s %-4s %-4s  %s\n' "$result" "$rule" "$tool" "$said"
  {
    printf '\n### %s: %s\n\n%s, %s: %s\n' "$rule" "$words" "$result" "$tool" "$said"
    # Tildes, since a rule may hold backquotes.
    if [ -f "$source" ]; then printf '\n~~~~\n%s\n~~~~\n' "$(formal "$rule" "$tool")"; fi
  } >>"$summary"
done 3<"$work/rules"

if [ -n "$refused" ]; then echo "Refused: a piece is not done while one of its rules is unproved."; exit 1; fi
if [ -n "$proved" ]; then echo "ok: every proof asked for holds."
else echo "No proof is due yet, so no rule was checked."
fi
