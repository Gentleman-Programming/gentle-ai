#!/bin/sh
# The fixed accepted archive pins runtime bytes but grants no effect permission.
# The separately approved caller command owns guest execution authority.
set -eu
umask 077
# Withhold all raw stock diagnostics; only fixed bounded owned messages escape.
exec 3>&2 2>/dev/null
# The installer passes /usr/bin:/bin, plus the NixOS system profile only after
# qualifying it root-only (#6429). Any other inherited PATH is replaced.
case "${PATH-}" in /usr/bin:/bin:/run/current-system/sw/bin) ;; *) PATH=/usr/bin:/bin;; esac
export PATH
fail() { printf 'STOP: %s\n' "$1" >&3; exit 1; }
test "$#" = 4 || fail 'invalid arguments'
test "$1" = --destination && test "$3" = --node-archive || fail 'invalid arguments'
destination=$2 archive=$4
case "$destination" in /*) ;; *) fail 'destination must be absolute';; esac
case "$archive" in /*) ;; *) fail 'archive must be absolute';; esac
parent=$(dirname -- "$destination")
name=$(basename -- "$destination")
case "$name" in ''|.|..|*[!A-Za-z0-9_.-]*) fail 'invalid destination';; esac
# One fixed official archive per kernel; beside it only utility spellings differ.
handoff=
loader=
case "$(uname -s)" in
    Linux)
        accepted=783130984963db7ba9cbd01089eaf2c2efb055c7c1693c943174b967b3050cb8 bytes=57224421
        sha256=sha256sum
        private_owner() { test "$(stat -c %u "$1")" = "$(id -u)" && test "$(stat -c %a "$1")" = 700; }
        directory_preimage() { stat -c '%d:%i:%u:%a' "$1"; }
        file_preimage() { stat -c '%d:%i:%s:%y:%z' "$1"; }
        bounded() { timeout --kill-after=2 15 "$@"; }
        publish() { mv -T --no-clobber "$1" "$2"; }
        # The official linux-x64 Node only starts through this fixed glibc loader.
        loader=/lib64/ld-linux-x86-64.so.2
        ;;
    Darwin)
        accepted=e1a97e14c99c803e96c7339403282ea05a499c32f8d83defe9ef5ec66f979ed1 bytes=52087559
        sha256='shasum -a 256'
        private_owner() { test "$(stat -f %u "$1")" = "$(id -u)" && test "$(stat -f %Mp%Lp "$1")" = 0700; }
        directory_preimage() { stat -f '%d:%i:%u:%Mp%Lp' "$1"; }
        file_preimage() { stat -f '%d:%i:%z:%Fm:%Fc' "$1"; }
        # timeout(1) equivalent: own process group, TERM at 15s, KILL 2s later.
        bounded() {
            perl -e 'my $pid = fork; defined $pid or exit 125;
                if (!$pid) { setpgrp; exec { $ARGV[0] } @ARGV; exit 127 }
                my $late = 0;
                $SIG{ALRM} = sub { $late = 1; kill TERM => -$pid; $SIG{ALRM} = sub { kill KILL => -$pid }; alarm 2 };
                alarm 15;
                while (waitpid($pid, 0) == -1) { exit 125 unless $!{EINTR} }
                my $status = $?; alarm 0;
                exit($late ? 124 : $status & 127 ? 128 + ($status & 127) : $status >> 8)' "$@"
        }
        # BSD mv has no no-replace rename: a directory raced into place would adopt
        # the stage as a child, so the installer publishes with RENAME_EXCL instead.
        handoff=stage
        ;;
    *) fail 'unsupported kernel';;
esac
private_parent() {
    test -d "$parent" && test ! -L "$parent" &&
    test "$(realpath -- "$parent")" = "$parent" &&
    private_owner "$parent"
}
private_parent || fail 'parent must be owned private canonical directory'
test "$destination" = "$parent/$name" || fail 'invalid destination'
test ! -e "$destination" && test ! -L "$destination" || fail 'destination already exists'
parent_preimage=$(directory_preimage "$parent")
verify_archive() {
    test -f "$1" && test ! -L "$1" || fail 'archive must be regular and physical'
    test "$(wc -c < "$1" | tr -d ' ')" = "$bytes" || fail 'archive size differs'
    # shellcheck disable=SC2086 # fixed per-kernel command words
    test "$($sha256 "$1" | cut -d ' ' -f1)" = "$accepted" || fail 'archive hash differs'
}
verify_archive "$archive"
archive_preimage=$(file_preimage "$archive")
stage=$(mktemp -d "$parent/.gentle-node-stage.XXXXXXXX")
cleanup() {
    status=$?
    trap - EXIT HUP INT TERM
    if test -n "$stage"; then
        if ! rm -rf -- "$stage"; then
            printf 'STOP: bootstrap cleanup failed\n' >&3
            status=1
        fi
    fi
    exit "$status"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
# All potentially verbose stock diagnostics stay private and are wholly withheld.
cp -- "$archive" "$stage/node.tgz" >"$stage/diagnostic" 2>&1 || fail 'staged archive copy failed'
test -f "$archive" && test ! -L "$archive" &&
    test "$(file_preimage "$archive")" = "$archive_preimage" || fail 'archive preimage changed'
verify_archive "$stage/node.tgz"
mkdir "$stage/original" "$stage/node" "$stage/home" "$stage/tmp" "$stage/config" "$stage/state"
: > "$stage/config/user.npmrc"
: > "$stage/config/global.npmrc"
# The exact accepted archive is the only archive ever parsed.
tar -xzf "$stage/node.tgz" -C "$stage/original" --strip-components=1 \
    >"$stage/diagnostic" 2>&1 || fail 'archive extraction failed'
find "$stage/original" -type l -exec sh -c '
    root=$1; shift
    for p do case "$(realpath "$p")" in "$root"/*) ;; *) exit 1;; esac; done
' sh "$stage/original" {} + >"$stage/diagnostic" 2>&1 || fail 'archive symlink escaped'
test -z "$(find "$stage/original" ! -type f ! -type d ! -type l -print -quit)" || fail 'nonregular archive object'
cp -RL "$stage/original/." "$stage/node/" >"$stage/diagnostic" 2>&1 || fail 'physical normalization failed'
# Dereferencing stock npm/npx links relocates their relative JavaScript imports.
# Keep the all-regular layout, but invoke each unchanged canonical package entry.
for name in npm npx; do
    test -f "$stage/node/lib/node_modules/npm/bin/$name-cli.js" || fail 'stock npm entry absent'
    cat > "$stage/node/bin/$name" <<'LAUNCHER'
#!/bin/sh
bin=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P) || exit 1
name=${0##*/}
case "$name" in npm|npx) ;; *) exit 1;; esac
exec "$bin/node" "$bin/../lib/node_modules/npm/bin/$name-cli.js" "$@"
LAUNCHER
    chmod 700 "$stage/node/bin/$name"
done
test -z "$(find "$stage/node" ! -type f ! -type d -print -quit)" || fail 'nonregular Node object'
# Restrict names to the complete stock inventory grammar used by the installer.
(cd "$stage/node" && find .) | awk '
    {if ($0 == ".") $0 = ""; else sub(/^\.\//, "")}
    $0 != "" && ($0 ~ /[^A-Za-z0-9_@.+\/-]/ || $0 ~ /(^|\/)\.\.?(\/|$)/) {bad=1}
    END {exit bad}
' || fail 'unknown Node path'
node=$stage/node/bin/node
npm=$stage/node/lib/node_modules/npm/bin/npm-cli.js
test -x "$node" && test -f "$npm" || fail 'stock runtime absent'
probe() {
    bounded env -i HOME="$stage/home" TMPDIR="$stage/tmp" \
        XDG_CONFIG_HOME="$stage/config" XDG_STATE_HOME="$stage/state" \
        PATH="$stage/node/bin:$PATH" NPM_CONFIG_USERCONFIG="$stage/config/user.npmrc" \
        NPM_CONFIG_GLOBALCONFIG="$stage/config/global.npmrc" \
        "$@"
}
# Outer Bash supplies per-UID PID limits. This portable shell supplies CPU time.
ulimit -t 60
probe "$node" --max-old-space-size=256 --version >"$stage/probe" 2>"$stage/diagnostic" || {
    # NixOS has no such loader unless nix-ld provides it: name that, not exit 127.
    test -z "$loader" || test -e "$loader" ||
        fail "Node cannot run: dynamic loader $loader is missing; on NixOS set programs.nix-ld.enable = true"
    fail 'stock Node probe failed'
}
test "$(cat "$stage/probe")" = v24.18.0 || fail 'stock Node version differs'
probe "$node" --max-old-space-size=256 "$npm" --version >"$stage/probe" 2>"$stage/diagnostic" || fail 'stock npm probe failed'
test "$(cat "$stage/probe")" = 11.16.0 || fail 'stock npm version differs'
for name in npm npx; do
    probe "$stage/node/bin/$name" --version >"$stage/probe" 2>"$stage/diagnostic" || fail 'stock package launcher probe failed'
    test "$(cat "$stage/probe")" = 11.16.0 || fail 'stock package launcher version differs'
done
# DATA provenance and full regular-file inventory are not execution authority.
printf 'accepted-archive-sha256=%s\nbytes=%s\nNode=24.18.0\nnpm=11.16.0\n' "$accepted" "$bytes" \
    > "$stage/node/BOOTSTRAP-PROVENANCE"
# pipefail needs bash, found on the fixed PATH like every other tool.
# shellcheck disable=SC2086 # fixed per-kernel command words
bash -o pipefail -c 'cd "$1" && shift && find . -type f -print0 | LC_ALL=C sort -z | xargs -0 "$@"' \
    bash "$stage/node" $sha256 > "$stage/inventory" 2>"$stage/diagnostic" || fail 'inventory failed'
mv "$stage/inventory" "$stage/node/BOOTSTRAP-SHA256SUMS"
private_parent && test "$(directory_preimage "$parent")" = "$parent_preimage" || fail 'parent preimage changed'
test ! -e "$destination" && test ! -L "$destination" || fail 'destination appeared'
if test "$handoff" = stage; then
    # Only the verified tree stays; the caller owns its publication and container.
    find "$stage" -mindepth 1 -maxdepth 1 ! -name node -exec rm -rf -- {} + || fail 'stage cleanup failed'
    staged=$stage/node
    stage=
    printf 'Node bootstrap staged: Node=24.18.0 npm=11.16.0 package-install=not-run launch=not-run Ready=false stage=%s\n' "$staged"
    exit 0
fi
publish "$stage/node" "$destination" >"$stage/diagnostic" 2>&1 || fail 'publication failed; inspect destination'
test ! -e "$stage/node" || fail 'publication refused'
# Publication can precede a transport/cleanup failure: callers must inspect state.
rm -rf -- "$stage" || fail 'published bootstrap cleanup failed'
stage=
printf 'Node bootstrap only: Node=24.18.0 npm=11.16.0 package-install=not-run launch=not-run Ready=false\n'
