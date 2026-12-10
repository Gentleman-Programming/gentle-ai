#!/usr/bin/env bash
# Regression test for the SIGPIPE restart setup in deploy/telemetry: all
# three services log to the journal, so restarting systemd-journald breaks
# their stdout/stderr pipe and the next write kills them with SIGPIPE,
# which systemd counts as a clean exit (Result=success, ExecMainStatus=13)
# that Restart=on-failure alone does not cover. Asserted statically: both
# units in this directory set Restart=on-failure and
# RestartForceExitStatus=SIGPIPE in [Service]; install.sh defines UNIT_DIR
# before GRAFANA_DROPIN_DIR; install_grafana writes a Grafana drop-in with
# the same setting plus RestartSec=5s (matching the units, so a flapping
# journald cannot exhaust StartLimitBurst) before `systemctl
# daemon-reload`, and then verifies the drop-in was actually parsed with
# `systemctl show grafana-server -p RestartForceExitStatus` before
# `systemctl enable --now grafana-server`; docs mention the setting.
# Finally the assertion block is extracted from install.sh and run against
# a stubbed `systemctl` on PATH (no root, no systemd), proving a missing
# setting exits non-zero before the unit is enabled and every accepted
# signal form passes. Run manually (not part of `go test`):
#   ./deploy/telemetry/sigpipe-restart.test.sh
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
INSTALL_SH="${SCRIPT_DIR}/install.sh"
DOCS="${REPO_ROOT}/docs/telemetry-collector.md"

fail() {
	printf 'FAIL: %s\n' "$1" >&2
	exit 1
}

# unit_service_section <unit-file>: prints that unit's [Service] section,
# where both the restart policy and the SIGPIPE exemption live.
unit_service_section() {
	awk '/^\[Service\]$/ { inside = 1; next } /^\[/ { inside = 0 } inside' "$1"
}

# assert_unit_restarts_on_sigpipe <unit-file>
assert_unit_restarts_on_sigpipe() {
	local unit="$1" section
	section="$(unit_service_section "${unit}")"
	printf '%s\n' "${section}" | grep -qx 'Restart=on-failure' ||
		fail "$(basename "${unit}"): [Service] does not set Restart=on-failure"
	printf '%s\n' "${section}" | grep -qx 'RestartForceExitStatus=SIGPIPE' ||
		fail "$(basename "${unit}"): [Service] does not set RestartForceExitStatus=SIGPIPE"
}

assert_unit_restarts_on_sigpipe "${SCRIPT_DIR}/gentle-telemetry.service"
assert_unit_restarts_on_sigpipe "${SCRIPT_DIR}/victoria-metrics.service"

printf 'PASS: both units force a restart on SIGPIPE\n'

# --- install.sh: the Grafana drop-in, its content, and its verification ---

# Everything below reads install_grafana() out of install.sh rather than
# grepping the whole script, so an unrelated daemon-reload elsewhere
# cannot satisfy the ordering assertions.
install_grafana_body="$(awk '
	/^install_grafana\(\) \{$/ { inside = 1; next }
	inside && /^\}$/ { inside = 0 }
	inside
' "${INSTALL_SH}")"
[[ -n "${install_grafana_body}" ]] || fail "install.sh has no install_grafana() body"

# body_line <extended regex>: line number, within install_grafana(), of the
# first line matching it (empty when absent). Anchor patterns on the whole
# command line where the text can also appear inside a message: the drop-in
# assertion's error message names `systemctl daemon-reload` too, and a
# substring match would point at that instead. The `systemctl show` command
# only appears in its own command substitution, so a substring is enough.
body_line() {
	printf '%s\n' "${install_grafana_body}" | grep -n -m1 -E "$1" | cut -d: -f1 || true
}

unit_dir_line="$(grep -n -m1 '^UNIT_DIR=' "${INSTALL_SH}" | cut -d: -f1 || true)"
dropin_dir_line="$(grep -n -m1 '^GRAFANA_DROPIN_DIR=' "${INSTALL_SH}" | cut -d: -f1 || true)"
[[ -n "${unit_dir_line}" ]] || fail "install.sh defines no UNIT_DIR"
[[ -n "${dropin_dir_line}" ]] || fail "install.sh defines no GRAFANA_DROPIN_DIR"
if ((unit_dir_line >= dropin_dir_line)); then
	fail "install.sh defines GRAFANA_DROPIN_DIR (line ${dropin_dir_line}) before UNIT_DIR (line ${unit_dir_line})"
fi

# The drop-in write carries both settings, so the comment's promise ("the
# same SIGPIPE restart setting", with RestartSec matching the units) is
# what install.sh actually writes.
dropin_line="$(printf '%s\n' "${install_grafana_body}" |
	grep -n -F 'GRAFANA_SIGPIPE_DROPIN' | grep -F 'RestartForceExitStatus=SIGPIPE' | cut -d: -f1 || true)"
[[ -n "${dropin_line}" ]] ||
	fail "install.sh does not write RestartForceExitStatus=SIGPIPE into the Grafana drop-in"
printf '%s\n' "${install_grafana_body}" | sed -n "${dropin_line}p" | grep -qF 'RestartSec=5s' ||
	fail "install.sh does not set RestartSec=5s in the Grafana drop-in, so a flapping journald can exhaust StartLimitBurst"

reload_line="$(body_line '^[[:space:]]*systemctl daemon-reload$')"
show_line="$(body_line 'systemctl show grafana-server -p RestartForceExitStatus')"
enable_line="$(body_line '^[[:space:]]*systemctl enable --now grafana-server$')"
[[ -n "${reload_line}" ]] || fail "install_grafana does not run systemctl daemon-reload"
[[ -n "${show_line}" ]] ||
	fail "install_grafana never verifies the drop-in with systemctl show grafana-server"
[[ -n "${enable_line}" ]] || fail "install_grafana does not run systemctl enable --now grafana-server"
if ((dropin_line >= reload_line)); then
	fail "install_grafana writes the Grafana drop-in (line ${dropin_line}) after daemon-reload (line ${reload_line})"
fi
if ((show_line <= reload_line || show_line >= enable_line)); then
	fail "the drop-in assertion (line ${show_line}) is not between daemon-reload (line ${reload_line}) and enable --now (line ${enable_line})"
fi

printf 'PASS: install.sh writes and verifies the Grafana SIGPIPE drop-in\n'

grep -qF 'RestartForceExitStatus=SIGPIPE' "${DOCS}" ||
	fail "docs/telemetry-collector.md does not mention RestartForceExitStatus=SIGPIPE"
grep -qF 'RestartSec=5s' "${DOCS}" ||
	fail "docs/telemetry-collector.md does not mention RestartSec=5s for Grafana"

printf 'PASS: docs document the SIGPIPE restart settings\n'

# --- the extracted assertion, run against a stubbed systemctl ---

tmp="$(mktemp -d)"
trap 'rm -rf "${tmp}"' EXIT

assertion_snippet="$(printf '%s\n' "${install_grafana_body}" | awk '
	/^[[:space:]]*systemctl daemon-reload[[:space:]]*$/ { capture = 1; next }
	/^[[:space:]]*systemctl enable --now grafana-server[[:space:]]*$/ { capture = 0 }
	capture
')"
[[ -n "${assertion_snippet}" ]] || fail "no assertion to extract between daemon-reload and enable --now"

fakebin="${tmp}/fakebin"
mkdir -p "${fakebin}"
# Answers `systemctl show grafana-server -p RestartForceExitStatus --value`
# with FAKE_FORCE_EXIT_STATUS: the runner below sets it to each form
# systemd may print for the configured signal, and to empty for "not
# applied".
cat >"${fakebin}/systemctl" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "${FAKE_FORCE_EXIT_STATUS}"
EOF
chmod +x "${fakebin}/systemctl"

harness="${tmp}/assertion.sh"
{
	printf '#!/usr/bin/env bash\nset -euo pipefail\n'
	printf 'GRAFANA_SIGPIPE_DROPIN=/etc/systemd/system/grafana-server.service.d/restart-on-sigpipe.conf\n'
	printf 'check() {\n'
	printf '%s\n' "${assertion_snippet}"
	printf '}\ncheck\n'
	printf 'printf "reached-enable\\n"\n'
} >"${harness}"
chmod +x "${harness}"

# run_assertion <stub output>: sets `status`, `out`, and `err`.
run_assertion() {
	out="${tmp}/out"
	err="${tmp}/err"
	status=0
	PATH="${fakebin}:${PATH}" FAKE_FORCE_EXIT_STATUS="$1" "${harness}" >"${out}" 2>"${err}" || status=$?
}

# systemd prints the configured signal by name or by number depending on
# version, so all three forms must be accepted.
for accepted in PIPE SIGPIPE 13; do
	run_assertion "${accepted}"
	[[ "${status}" -eq 0 ]] ||
		fail "assertion rejected RestartForceExitStatus=${accepted} (status ${status}): $(cat "${err}")"
	grep -qx 'reached-enable' "${out}" ||
		fail "assertion for RestartForceExitStatus=${accepted} did not reach enable"
done

printf 'PASS: the drop-in assertion accepts PIPE, SIGPIPE, and 13\n'

run_assertion ""
[[ "${status}" -ne 0 ]] || fail "assertion passed with an empty RestartForceExitStatus"
grep -qx 'reached-enable' "${out}" &&
	fail "assertion with an empty RestartForceExitStatus still reached enable"
grep -qF 'RestartForceExitStatus' "${err}" ||
	fail "assertion failure did not name RestartForceExitStatus: $(cat "${err}")"

printf 'PASS: a missing drop-in setting fails before grafana-server is enabled\n'
