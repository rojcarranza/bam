#!/usr/bin/env bash
# Reruns every check in this folder with TLC and fails unless each one ends as
# listed: the rules hold, each good outcome is reachable, and each safeguard
# taken out breaks its rule. Needs Java 17 or later and curl.
#
#   docs/models/check.sh [folder to keep tla2tools.jar and the output in]
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
work=${1:-${XDG_CACHE_HOME:-$HOME/.cache}/bam-models}
mkdir -p "$work/out"
jar="$work/tla2tools.jar"
url=https://github.com/tlaplus/tlaplus/releases/download/v1.7.4/tla2tools.jar
sha=936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88
[ -f "$jar" ] || curl -sSfL -o "$jar" "$url"
# a stock Mac has shasum, not sha256sum
if command -v sha256sum >/dev/null; then sum=$(sha256sum "$jar"); else sum=$(shasum -a 256 "$jar"); fi
[ "${sum%% *}" = "$sha" ] || { echo "FAIL  $jar is not tla2tools 1.7.4; delete it and rerun" >&2; exit 1; }

# constants of SetRun, overridden by NAME=VALUE arguments
setrun_cfg() {
	local def kv k v
	printf 'SPECIFICATION Spec\nVIEW View\nSYMMETRY Sym\nCONSTANTS\n'
	# no associative array: a stock Mac has bash 3
	for def in 'Bams={t1, t2}' 'Runs={1, 2}' 'StageOf=<- Stage2' MaxStops=2 MaxCrashes=1 \
		MaxBad=1 MaxRefused=0 MaxDropped=1 MaxOther=1 MaxReruns=1 MaxLost=1 \
		RELOAD=TRUE NOTE_FIRST=TRUE COUNT_UNKNOWN=TRUE LOCKED=TRUE GATED=TRUE \
		AWAY_STOPS=TRUE LOST_STOPS=TRUE; do
		k=${def%%=*} v=${def#*=}
		for kv in "$@"; do
			if [ "${kv%%=*}" = "$k" ]; then v=${kv#*=}; fi
		done
		case $v in
		'<-'*) echo "  $k $v" ;;
		*) echo "  $k = $v" ;;
		esac
	done
}

failed=0
# run NAME MODULE EXPECTED: EXPECTED is "holds" or the rule TLC must report broken
run() {
	local name=$1 module=$2 want=$3 out="$work/out/$1.txt" got
	cp "$here/$module.tla" "$here/SetRun.tla" "$work/out/"
	(cd "$work/out" && java -XX:+UseParallelGC -Xmx2g -cp "$jar" tlc2.TLC -workers 4 -deadlock -nowarning \
		-metadir "$work/states/$name" -config "$name.cfg" "$module" >"$out" 2>&1) || true
	rm -rf "$work/states/$name"
	if grep -q 'No error has been found' "$out"; then
		got=holds
	else
		got=$(sed -nE 's/^Error: (Invariant|Action property) ([A-Za-z0-9]+) is violated.*/\2/p' "$out" | head -1)
		# TLC does not name a broken temporal property; FileLock has only Done
		if grep -q 'Temporal properties were violated' "$out"; then got=Done; fi
	fi
	if [ "$got" = "$want" ]; then
		echo "ok    $name: $want | $(grep 'distinct states found' "$out" | tail -1)"
	else
		echo "FAIL  $name: wanted $want, got ${got:-no result}; see $out"
		failed=1
	fi
}

check() { # check NAME EXPECTED "RULES" CONSTANT=VALUE...
	local name=$1 want=$2 rules=$3 rule
	shift 3
	{
		setrun_cfg "$@"
		for rule in $rules; do
			if [ "$rule" = Done ]; then echo "PROPERTY Done"; else echo "INVARIANT $rule"; fi
		done
	} >"$work/out/$name.cfg"
	run "$name" SetRunMC "$want"
}

all="OneBuildPerRun NoLostBuild StageOrder OneWorker OneRestart FailedMeansFailed Done"
check interrupts holds "$all"
check restarts holds "$all" MaxBad=2 MaxOther=0
check refusals holds "$all" MaxRefused=1 MaxOther=0
check parallel holds "$all" 'Runs={1, 2, 3}' 'StageOf=<- Parallel' MaxStops=1 MaxCrashes=1 MaxDropped=0 MaxOther=0
check reach-stop NeverSucceedsAfterStop NeverSucceedsAfterStop
check reach-crash NeverSucceedsAfterCrash NeverSucceedsAfterCrash
check reach-rerun NeverSucceedsAfterRerun NeverSucceedsAfterRerun
check reach-lost NeverSucceedsAfterLost NeverSucceedsAfterLost
check break-away-fails FailedMeansFailed FailedMeansFailed AWAY_STOPS=FALSE MaxStops=0 MaxCrashes=0
check break-lost-answer-fails OneBuildPerRun OneBuildPerRun LOST_STOPS=FALSE MaxStops=0 MaxCrashes=0 MaxDropped=0 MaxOther=0
check break-lost-restart-due OneRestart OneRestart COUNT_UNKNOWN=FALSE MaxStops=0 MaxCrashes=0 MaxBad=2 MaxOther=0
check break-no-reread OneBuildPerRun OneBuildPerRun RELOAD=FALSE MaxStops=1 MaxCrashes=0
check break-no-sent-time OneBuildPerRun OneBuildPerRun NOTE_FIRST=FALSE
check break-lost-build NoLostBuild NoLostBuild NOTE_FIRST=FALSE
check break-reopened-success Done Done RELOAD=FALSE MaxStops=1 MaxCrashes=0
check break-unknown-restart-due OneRestart OneRestart COUNT_UNKNOWN=FALSE MaxBad=2 MaxOther=0
check break-no-lock OneWorker OneWorker LOCKED=FALSE
check break-no-gate StageOrder StageOrder GATED=FALSE

ui() { # ui NAME EXPECTED RULE CLOSE_QUESTION DROP_OLD
	printf 'SPECIFICATION Spec\nCONSTANTS\n  CLOSE_QUESTION = %s\n  DROP_OLD = %s\n  MaxGen = 4\nINVARIANT %s\n' "$4" "$5" "$3" >"$work/out/$1.cfg"
	cp "$here/UiSwitch.tla" "$work/out/"
	run "$1" UiSwitch "$2"
}
ui switch-yes holds YesHitsItsServer TRUE TRUE
ui switch-shown holds ShownIsCurrent TRUE TRUE
ui reach-switch NeverActsAfterSwitch NeverActsAfterSwitch TRUE TRUE
ui break-question-left-open YesHitsItsServer YesHitsItsServer FALSE TRUE
ui break-old-answer-shown ShownIsCurrent ShownIsCurrent TRUE FALSE

lock() { # lock NAME EXPECTED RULE... then CONSTANT=VALUE...
	local name=$1 want=$2 rules=$3 rule def k v kv
	shift 3
	{
		printf 'SPECIFICATION Spec\nCONSTANTS\n'
		for def in 'Bams={t1, t2, t3}' MaxCrash=2 'WinBams={}' SHARE=TRUE CHECKED_REMOVE=TRUE RECHECK=TRUE REMOVE_HELD=TRUE DROPS_ON_CRASH=TRUE; do
			k=${def%%=*} v=${def#*=}
			for kv in "$@"; do
				if [ "${kv%%=*}" = "$k" ]; then v=${kv#*=}; fi
			done
			echo "  $k = $v"
		done
		for rule in $rules; do
			if [ "$rule" = Done ]; then echo "PROPERTY Done"; else echo "INVARIANT $rule"; fi
		done
	} >"$work/out/$name.cfg"
	cp "$here/FileLock.tla" "$work/out/"
	run "$name" FileLock "$want"
}
locks="OneHolder NothingLost Done"
lock lock holds "$locks"
lock lock-windows holds "$locks" 'WinBams={t1, t2, t3}'
lock lock-gitbash-wsl holds "$locks" 'WinBams={t1}'
lock lock-gitbash-wsl-2 holds "$locks" 'WinBams={t1, t2}'
lock reach-save-after-crash NeverSavesAfterCrash NeverSavesAfterCrash
lock reach-gone-file NeverLocksAGoneFile NeverLocksAGoneFile
lock break-no-recheck OneHolder OneHolder RECHECK=FALSE
lock break-no-recheck-lost NothingLost NothingLost RECHECK=FALSE
lock break-close-before-remove OneHolder OneHolder REMOVE_HELD=FALSE
lock break-crash-keeps-lock Done Done DROPS_ON_CRASH=FALSE
lock break-no-share OneHolder OneHolder SHARE=FALSE 'WinBams={t1}'
lock break-no-share-lost NothingLost NothingLost SHARE=FALSE 'WinBams={t1}'
lock break-unchecked-remove OneHolder OneHolder CHECKED_REMOVE=FALSE 'WinBams={t1}'

exit $failed
