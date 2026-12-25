#!/usr/bin/env bash
# Offline A/B smoke test. Never use the user's daemon, cache, config or state.
set -euo pipefail
cd "$(dirname "$0")/.."
work=$(mktemp -d /tmp/rollcue-ab.XXXXXXXX)
pid=
cleanup() {
    if [[ -n $pid ]]; then
        kill "$pid" 2>/dev/null || true
        wait "$pid" || true
    fi
    rm -rf "$work"
}
trap cleanup EXIT
bin=$work/rollcue
go build -o "$bin" ./cmd/rollcue
clip=$work/PRIVATE-clip.mp4
ffmpeg -nostdin -v error -f lavfi -i color=s=160x90:r=30 -t 3 -c:v libx264 "$clip"
export XDG_CONFIG_HOME=$work/config XDG_RUNTIME_DIR=$work/runtime
export XDG_CACHE_HOME=$work/cache XDG_DATA_HOME=$work/data
log=$XDG_DATA_HOME/rollcue/diagnostics.jsonl

check() {
    local ahead=$1
    shift
    "$bin" serve --dry-run --software --idle 0s "$@" &
    pid=$!
    for ((i=0; i<100; i++)); do
        if "$bin" status 2>/dev/null | jq -e --argjson a "$ahead" \
            '.dry_run and .prefetch == $a and .sessions == 0' >/dev/null; then break; fi
        sleep .05
    done
    ((i<100)) || { echo 'Unexpected daemon status' >&2; return 1; }
    "$bin" play "$clip" >/dev/null
    "$bin" add "$clip" >/dev/null
    for ((i=0; i<300; i++)); do
        if grep -q '"session_end"' "$log"; then break; fi
        sleep .1
    done
    kill -TERM "$pid"
    wait "$pid"
    pid=
    if grep -q PRIVATE "$log"; then echo 'Filename in diagnostics' >&2; return 1; fi
    jq -es --argjson a "$ahead" '
        def pos($name;$id): first(to_entries[] | select(.value.event==$name and .value.track==$id) | .key);
        .[0].event=="daemon_start" and .[0].dry_run and .[0].prefetch==$a and
        .[-1].event=="daemon_end" and
        ([.[] | select(.event=="session_start" or .event=="session_end") | .session]==[1,1]) and
        ([.[] | select(.event=="track_end" and .result=="ok") | .track]==[1,2]) and
        ([.[] | select(.event=="normalize_start" and .track==2) | (.ahead // false)]==[$a]) and
        ((pos("normalize_start";2) < pos("track_end";1))==$a) and
        (([.[] | select(.event=="pace" and .track and .video and .audio and .ts_kbps>0) | .track] | unique)==[1,2]) and
        ($a or any(.[]; .event=="fill_start")) and
        all(.[]; .time and (.dropped // 0)==0 and .event!="bitrate")
    ' "$log" >/dev/null || { echo "Unexpected diagnostic sequence: prefetch=$ahead" >&2; return 1; }
    echo "dry-run prefetch=$ahead: PASS"
    printf 'time\tevent\ttrack\tahead\tvideo_lag_ms\taudio_lag_ms\n'
    jq -r 'select(.event != "pace" or .track==1) | [.time,.event,.track,.ahead,.video.lag_ms,.audio.lag_ms] | @tsv' "$log"
    mv "$log" "$work/$ahead.jsonl"
}
check true
check false --no-prefetch
