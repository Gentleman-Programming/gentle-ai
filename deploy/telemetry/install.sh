#!/usr/bin/env bash
# Installs and starts the gentle-telemetry collector on an AlmaLinux/RHEL 9
# VPS (cPanel/WHM + Apache, not Caddy): the binary, systemd units (service,
# backup service, backup timer), and — with --domain — a rendered Apache
# vhost template for the operator to append by hand.
#
# Subdomains on the reference server are explicit <VirtualHost> blocks
# appended to /etc/apache2/conf.d/includes/post_virtualhost_global.conf,
# not cPanel accounts — an EasyApache "userdata" include is never loaded
# for them. This script never edits that file itself; see the printed
# steps at the end and docs/telemetry-collector.md.
#
# Usage:
#   sudo ./install.sh --release-tag v0.1.0
#   sudo ./install.sh --local-source /path/to/gentle-ai/checkout
#   sudo ./install.sh --local-source /path/to/gentle-ai/checkout \
#       --domain telemetry.example.com --with-grafana
#   sudo ./install.sh --local-source /path/to/gentle-ai/checkout \
#       --with-victoria-metrics --with-grafana
#
# gentle-telemetry (cmd/gentle-telemetry) is not yet wired into
# .goreleaser.yaml — see docs/telemetry-collector.md for why — so there is
# no published release asset today. Use --local-source to build from a
# checkout until that changes; --release-tag is kept for when it does.
#
# This script never touches the live Apache configuration beyond rendering
# the vhost template to a file under /root: it does not append to
# post_virtualhost_global.conf, run configtest, reload httpd, or issue or
# renew a TLS certificate. Those stay explicit operator steps, printed at
# the end in the order they must run.
#
# --with-grafana additionally installs Grafana OSS (free, self-hosted) on
# this same VPS with a read-only dashboard over the collector's database;
# see docs/telemetry-collector.md#grafana-dashboards.
set -euo pipefail

REPO="Gentleman-Programming/gentle-ai"
RELEASE_TAG=""
LOCAL_SOURCE=""
WITH_GRAFANA="false"
WITH_VICTORIA_METRICS="false"
VICTORIA_METRICS_VERSION="v1.152.0"
DOMAIN=""
ADDRESS=""
BIN_DEST="/usr/local/bin/gentle-telemetry"
UNIT_DIR="/etc/systemd/system"
CONFIG_DIR="/etc/gentle-telemetry"
STATE_DIR="/var/lib/gentle-telemetry"
VM_BIN_DEST="/usr/local/bin/victoria-metrics"
VM_CONFIG_DIR="/etc/victoria-metrics"
VM_STATE_DIR="/var/lib/victoria-metrics"
# Where systemd keeps DynamicUser state; only the migration reads it.
PRIVATE_STATE_ROOT="/var/lib/private"
APACHE_INCLUDE_FILE="/etc/apache2/conf.d/includes/post_virtualhost_global.conf"
RENDERED_VHOST="/root/telemetry-vhost.conf.rendered"
GRAFANA_INI="/etc/grafana/grafana.ini"
GRAFANA_PROVISIONING_DIR="/etc/grafana/provisioning"
GRAFANA_DASHBOARD_DIR="${GRAFANA_PROVISIONING_DIR}/dashboards/gentle-ai"
GRAFANA_ADMIN_PASSWORD_FILE="/etc/grafana/admin-password"
# Grafana's unit belongs to its RPM, so an edit to it would not survive a
# package upgrade; the drop-in carries the same SIGPIPE restart setting the
# collector and VictoriaMetrics units set inline.
GRAFANA_DROPIN_DIR="${UNIT_DIR}/grafana-server.service.d"
GRAFANA_SIGPIPE_DROPIN="${GRAFANA_DROPIN_DIR}/restart-on-sigpipe.conf"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

usage() {
	cat >&2 <<EOF
Usage: $0 (--release-tag <tag> | --local-source <path>)
          [--domain <fqdn>] [--with-grafana]
          [--with-victoria-metrics] [--victoria-metrics-version <tag>]
          [--address <ipv4|*>]

  --address  Address to bind the rendered <VirtualHost> blocks to. On a
             cPanel/WHM Apache box, a "*:80"/"*:443" block is silently
             skipped once any other vhost is bound to the server's IPv4
             address instead of "*" (name-based selection only happens
             among vhosts bound to the same address). By default this is
             detected from \${APACHE_INCLUDE_FILE}; pass this flag to
             override that detection.

  --with-victoria-metrics    Install single-node VictoriaMetrics
                              (deploy/telemetry/victoria-metrics.service)
                              and point it at the collector's /metrics
                              endpoint. Off by default. With --with-grafana,
                              also provisions a "gentle-runtime-vm"
                              datasource.
  --victoria-metrics-version Release tag to install. Default: v1.152.0.
EOF
	exit 1
}

while [[ $# -gt 0 ]]; do
	case "$1" in
	--release-tag)
		RELEASE_TAG="$2"
		shift 2
		;;
	--local-source)
		LOCAL_SOURCE="$2"
		shift 2
		;;
	--domain)
		DOMAIN="$2"
		shift 2
		;;
	--address)
		ADDRESS="$2"
		shift 2
		;;
	--with-grafana)
		WITH_GRAFANA="true"
		shift
		;;
	--with-victoria-metrics)
		WITH_VICTORIA_METRICS="true"
		shift
		;;
	--victoria-metrics-version)
		VICTORIA_METRICS_VERSION="$2"
		shift 2
		;;
	-h | --help)
		usage
		;;
	*)
		printf 'unknown argument: %s\n' "$1" >&2
		usage
		;;
	esac
done

if [[ -z "${RELEASE_TAG}" && -z "${LOCAL_SOURCE}" ]]; then
	usage
fi

# validate_ipv4_or_star accepts "*" or a dotted-quad IPv4 address with every
# octet in 0-255. Used for --address so a typo produces a clear error here
# rather than silently rendering a broken <VirtualHost> line.
validate_ipv4_or_star() {
	local addr="$1"
	if [[ "${addr}" == "*" ]]; then
		return 0
	fi
	if [[ ! "${addr}" =~ ^([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})$ ]]; then
		return 1
	fi
	local octet
	for octet in "${BASH_REMATCH[@]:1}"; do
		# Force base 10: a leading zero would otherwise make bash read the
		# octet as octal, and "08"/"09" would abort the arithmetic instead of
		# being compared.
		if ((10#${octet} > 255)); then
			return 1
		fi
	done
	return 0
}

if [[ -n "${ADDRESS}" ]] && ! validate_ipv4_or_star "${ADDRESS}"; then
	printf 'invalid --address value: %s (expected an IPv4 address such as 203.0.113.10, or "*")\n' "${ADDRESS}" >&2
	exit 1
fi

if [[ "$(id -u)" -ne 0 ]]; then
	printf 'this script must run as root (use sudo)\n' >&2
	exit 1
fi

arch="$(uname -m)"
case "${arch}" in
amd64 | x86_64) goarch="amd64" ;;
arm64 | aarch64) goarch="arm64" ;;
*)
	printf 'unsupported architecture: %s\n' "${arch}" >&2
	exit 1
	;;
esac

install_from_release() {
	local tag="$1"
	local asset="gentle-telemetry_${tag#v}_linux_${goarch}.tar.gz"
	local url="https://github.com/${REPO}/releases/download/${tag}/${asset}"
	local tmp
	tmp="$(mktemp -d)"
	trap 'rm -rf "${tmp}"' RETURN

	printf 'downloading %s\n' "${url}"
	curl -fsSL "${url}" -o "${tmp}/${asset}"
	tar -xzf "${tmp}/${asset}" -C "${tmp}"
	install -m 0755 "${tmp}/gentle-telemetry" "${BIN_DEST}"
}

install_from_source() {
	local src="$1"
	if ! command -v go >/dev/null 2>&1; then
		printf 'go toolchain not found; install Go or use --release-tag instead\n' >&2
		exit 1
	fi
	printf 'building gentle-telemetry from %s\n' "${src}"
	(cd "${src}" && CGO_ENABLED=0 GOARCH="${goarch}" GOOS=linux go build -o "${BIN_DEST}.new" ./cmd/gentle-telemetry)
	mv "${BIN_DEST}.new" "${BIN_DEST}"
	chmod 0755 "${BIN_DEST}"
}

if [[ -n "${RELEASE_TAG}" ]]; then
	install_from_release "${RELEASE_TAG}"
else
	install_from_source "${LOCAL_SOURCE}"
fi

# sqlite3 (the CLI, not a Go dependency: the binary itself is cgo-free and
# self-contained) is required by gentle-telemetry-backup.service's
# `sqlite3 .backup` snapshot step.
if ! command -v sqlite3 >/dev/null 2>&1; then
	dnf install -y sqlite
fi

if ! command -v rclone >/dev/null 2>&1; then
	dnf install -y rclone 2>/dev/null || curl -fsS https://rclone.org/install.sh | bash
fi

# create_telemetry_user idempotently creates the static system user/group
# gentle-telemetry.service runs as. A static user (rather than systemd's
# DynamicUser) gives Grafana a stable, grantable path: DynamicUser would
# materialize StateDirectory under /var/lib/private/<name> with a symlink
# at STATE_DIR, and granting Grafana search access on /var/lib/private
# widens that directory beyond the 0700 systemd requires, which makes the
# unit refuse to (re)start on the next restart.
create_telemetry_user() {
	if getent passwd gentle-telemetry >/dev/null 2>&1; then
		return
	fi
	printf 'creating system user/group gentle-telemetry\n'
	useradd --system --home-dir "${STATE_DIR}" --shell /sbin/nologin --user-group gentle-telemetry
}

# migrate_dynamic_user_layout moves an existing DynamicUser install (STATE_DIR
# is a symlink to the private state directory) onto the static-user layout.
# The data is staged next to STATE_DIR first, so an interrupted run can be
# resumed by running the installer again, and the private root only ever
# loses the one ACL entry this kit used to add. Prints one line per step
# actually taken; a fresh or already migrated install prints nothing.
migrate_dynamic_user_layout() {
	local old="${PRIVATE_STATE_ROOT}/gentle-telemetry" staging="${STATE_DIR}.migrating" link
	if [[ -d "${staging}" && ! -L "${staging}" ]]; then
		printf 'resuming an interrupted migration from %s\n' "${staging}"
	elif [[ -L "${STATE_DIR}" ]]; then
		# Only the exact link systemd wrote is followed, never a prefix match,
		# and only when it points at a real root-owned directory: a unit that
		# was installed but never started leaves a dangling link behind.
		link="$(readlink "${STATE_DIR}")"
		[[ "${link}" == "${old}" || "${link}" == "private/gentle-telemetry" ]] || return 0
		if [[ ! -d "${old}" || -L "${old}" || "$(stat -c '%u' "${old}")" != "0" ]]; then
			printf 'leaving %s alone: %s is not a root-owned directory\n' "${STATE_DIR}" "${old}"
			return 0
		fi
		printf 'migrating %s off the DynamicUser layout\n' "${STATE_DIR}"
		if systemctl is-active --quiet gentle-telemetry.service 2>/dev/null; then
			systemctl stop gentle-telemetry.service
			printf '  stopped gentle-telemetry.service\n'
		fi
		mv "${old}" "${staging}"
		printf '  staged %s as %s\n' "${old}" "${staging}"
	else
		return 0
	fi
	if [[ -L "${STATE_DIR}" ]]; then
		rm "${STATE_DIR}"
		printf '  removed symlink %s\n' "${STATE_DIR}"
	elif [[ -d "${STATE_DIR}" ]]; then
		rmdir "${STATE_DIR}" 2>/dev/null || { printf 'refusing to overwrite the non-empty %s; move it aside and rerun\n' "${STATE_DIR}" >&2; exit 1; }
	fi
	mv "${staging}" "${STATE_DIR}"
	printf '  moved the state to %s\n' "${STATE_DIR}"
	chown -R gentle-telemetry:gentle-telemetry "${STATE_DIR}"
	printf '  chowned %s to gentle-telemetry:gentle-telemetry\n' "${STATE_DIR}"
	if [[ -d "${PRIVATE_STATE_ROOT}" ]]; then
		if command -v setfacl >/dev/null 2>&1 && getfacl -p "${PRIVATE_STATE_ROOT}" 2>/dev/null | grep -q '^user:grafana:'; then
			setfacl -x u:grafana "${PRIVATE_STATE_ROOT}"
			printf '  removed the grafana ACL entry from %s\n' "${PRIVATE_STATE_ROOT}"
		fi
		if [[ "$(stat -c '%a' "${PRIVATE_STATE_ROOT}")" != "700" ]]; then
			chmod 0700 "${PRIVATE_STATE_ROOT}"
			printf '  restored %s to mode 0700\n' "${PRIVATE_STATE_ROOT}"
		fi
	fi
}

create_telemetry_user
migrate_dynamic_user_layout

mkdir -p "${CONFIG_DIR}" "${STATE_DIR}"
chmod 0755 "${CONFIG_DIR}"
chown gentle-telemetry:gentle-telemetry "${STATE_DIR}"

if [[ ! -f "${CONFIG_DIR}/summary.token" ]]; then
	printf 'generating a new /v1/summary bearer token at %s/summary.token\n' "${CONFIG_DIR}"
	umask 0177
	if command -v openssl >/dev/null 2>&1; then
		openssl rand -hex 32 >"${CONFIG_DIR}/summary.token"
	else
		head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' >"${CONFIG_DIR}/summary.token"
	fi
	umask 0022
else
	printf '%s/summary.token already exists; leaving it in place (see the rotation steps in docs/telemetry-collector.md)\n' "${CONFIG_DIR}"
fi

if [[ ! -f "${CONFIG_DIR}/backup.env" ]]; then
	cat >"${CONFIG_DIR}/backup.env" <<'EOF'
# Configure the rclone remote:path the nightly backup uploads to, e.g.:
# GENTLE_TELEMETRY_BACKUP_REMOTE=b2:my-bucket/gentle-telemetry
GENTLE_TELEMETRY_BACKUP_REMOTE=
EOF
	printf 'wrote a placeholder %s/backup.env - set GENTLE_TELEMETRY_BACKUP_REMOTE before enabling the backup timer\n' "${CONFIG_DIR}"
fi

install -m 0644 "${SCRIPT_DIR}/gentle-telemetry.service" "${UNIT_DIR}/gentle-telemetry.service"
# The collector's runtime store follows the VictoriaMetrics decision: with
# --with-victoria-metrics it stops writing raw runtime rows and serves counters
# on /metrics for the scrape; otherwise an existing choice is left alone and a
# fresh install stays on sqlite. Applied on the next collector restart.
if [[ "${WITH_VICTORIA_METRICS}" != "true" ]] && [[ ! -f "${CONFIG_DIR}/runtime.env" ]]; then
	printf '# GENTLE_TELEMETRY_RUNTIME_STORE_FLAG=--runtime-store=metrics\n' >"${CONFIG_DIR}/runtime.env"
	chmod 0644 "${CONFIG_DIR}/runtime.env"
fi
install -m 0755 "${SCRIPT_DIR}/gentle-telemetry-backup" /usr/local/bin/gentle-telemetry-backup
install -m 0644 "${SCRIPT_DIR}/gentle-telemetry-backup.service" "${UNIT_DIR}/gentle-telemetry-backup.service"
install -m 0644 "${SCRIPT_DIR}/gentle-telemetry-backup.timer" "${UNIT_DIR}/gentle-telemetry-backup.timer"

systemctl daemon-reload
systemctl enable --now gentle-telemetry.service

if grep -q '^GENTLE_TELEMETRY_BACKUP_REMOTE=.\+' "${CONFIG_DIR}/backup.env"; then
	systemctl enable --now gentle-telemetry-backup.timer
else
	printf 'skipping gentle-telemetry-backup.timer: set GENTLE_TELEMETRY_BACKUP_REMOTE in %s/backup.env, then run:\n' "${CONFIG_DIR}"
	printf '  systemctl enable --now gentle-telemetry-backup.timer\n'
fi

# create_victoria_metrics_user idempotently creates the static system
# user/group victoria-metrics.service runs as, mirroring
# create_telemetry_user's reasoning: a static user gives the storage
# directory a stable, real path rather than DynamicUser's
# /var/lib/private/<name> indirection.
create_victoria_metrics_user() {
	if getent passwd victoria-metrics >/dev/null 2>&1; then
		return
	fi
	printf 'creating system user/group victoria-metrics\n'
	useradd --system --home-dir "${VM_STATE_DIR}" --shell /sbin/nologin --user-group victoria-metrics
}

# install_victoria_metrics idempotently installs single-node
# VictoriaMetrics: the pinned release binary (checksum-verified), its
# scrape config, and its systemd unit, then waits for it to answer
# healthy. Re-running skips the download once the installed binary
# already reports ${VICTORIA_METRICS_VERSION} via `victoria-metrics
# --version`; the directories, unit, and scrape config are always
# (re)installed so a changed scrape config or a version bump still takes
# effect without a download.
install_victoria_metrics() {
	local asset="victoria-metrics-linux-amd64-${VICTORIA_METRICS_VERSION}.tar.gz"
	local checksums_file="victoria-metrics-linux-amd64-${VICTORIA_METRICS_VERSION}_checksums.txt"
	local base_url="https://github.com/VictoriaMetrics/VictoriaMetrics/releases/download/${VICTORIA_METRICS_VERSION}"

	create_victoria_metrics_user

	if [[ -x "${VM_BIN_DEST}" ]] && "${VM_BIN_DEST}" --version 2>&1 | grep -qF -- "-${VICTORIA_METRICS_VERSION}-"; then
		printf '%s already reports %s; skipping download\n' "${VM_BIN_DEST}" "${VICTORIA_METRICS_VERSION}"
	else
		local tmp
		tmp="$(mktemp -d)"
		trap 'rm -rf "${tmp}"' RETURN

		printf 'downloading %s\n' "${base_url}/${asset}"
		curl -fsSL "${base_url}/${asset}" -o "${tmp}/${asset}"
		curl -fsSL "${base_url}/${checksums_file}" -o "${tmp}/${checksums_file}"

		# Verify only the exact asset's line, fail closed on any mismatch or
		# missing entry. The release's checksums file is already formatted
		# as "<sha256>  <filename>" per line, i.e. sha256sum -c's own
		# output format, so the filtered single line needs no reformatting.
		if ! grep -F "  ${asset}" "${tmp}/${checksums_file}" >"${tmp}/${asset}.sha256"; then
			printf 'checksum entry for %s not found in %s\n' "${asset}" "${checksums_file}" >&2
			exit 1
		fi
		(cd "${tmp}" && sha256sum -c "${asset}.sha256")

		tar -xzf "${tmp}/${asset}" -C "${tmp}" victoria-metrics-prod
		install -m 0755 "${tmp}/victoria-metrics-prod" "${VM_BIN_DEST}"
	fi

	mkdir -p "${VM_STATE_DIR}" "${VM_CONFIG_DIR}"
	chown victoria-metrics:victoria-metrics "${VM_STATE_DIR}"
	chmod 0750 "${VM_STATE_DIR}"

	install -m 0644 "${SCRIPT_DIR}/victoria-metrics.service" "${UNIT_DIR}/victoria-metrics.service"
	install -m 0644 "${SCRIPT_DIR}/victoria-metrics-scrape.yaml" "${VM_CONFIG_DIR}/scrape.yaml"

	systemctl daemon-reload
	systemctl enable --now victoria-metrics.service

	printf 'waiting for VictoriaMetrics to answer healthy on 127.0.0.1:8428/health\n'
	local _attempt
	for _attempt in $(seq 1 30); do
		if curl -fsS -o /dev/null "http://127.0.0.1:8428/health"; then
			printf 'VictoriaMetrics is healthy\n'
			return
		fi
		sleep 1
	done
	printf 'VictoriaMetrics did not answer healthy on http://127.0.0.1:8428/health after 30s\n' >&2
	exit 1
}

if [[ "${WITH_VICTORIA_METRICS}" == "true" ]]; then
	install_victoria_metrics
	printf 'GENTLE_TELEMETRY_RUNTIME_STORE_FLAG=--runtime-store=metrics\n' >"${CONFIG_DIR}/runtime.env"
	chmod 0644 "${CONFIG_DIR}/runtime.env"
	printf 'runtime store -> metrics (%s/runtime.env)\n' "${CONFIG_DIR}"
fi

# set_ini_kv upserts key = value under [section] in an ini file, creating
# the section if it does not exist yet. Used for grafana.ini below, since
# it ships with these settings commented out rather than absent.
set_ini_kv() {
	local file="$1" section="$2" key="$3" value="$4"
	if ! grep -q "^\[${section}\]" "${file}" 2>/dev/null; then
		printf '\n[%s]\n%s = %s\n' "${section}" "${key}" "${value}" >>"${file}"
		return
	fi
	awk -v section="${section}" -v key="${key}" -v value="${value}" '
		BEGIN { in_section = 0; done = 0 }
		/^\[/ {
			if (in_section && !done) { print key " = " value; done = 1 }
			in_section = ($0 == "[" section "]")
			print
			next
		}
		{
			if (in_section && $0 ~ "^" key " *=") {
				print key " = " value
				done = 1
				next
			}
			print
		}
		END { if (in_section && !done) print key " = " value }
	' "${file}" >"${file}.tmp"
	# The redirection above creates ${file}.tmp fresh under the script's
	# own umask, and mv would otherwise replace ${file}'s inode with that
	# looser mode/ownership — silently widening access to a file that can
	# hold the Grafana admin password. Carry over the original file's mode
	# and owner first, falling back to a restrictive default if it somehow
	# does not exist yet.
	if [[ -e "${file}" ]]; then
		chmod --reference="${file}" "${file}.tmp"
		chown --reference="${file}" "${file}.tmp"
	else
		chmod 0640 "${file}.tmp"
		chown root:grafana "${file}.tmp" 2>/dev/null || true
	fi
	mv "${file}.tmp" "${file}"
}

grafana_cli() {
	if command -v grafana >/dev/null 2>&1; then
		grafana cli --homepath /usr/share/grafana "$@"
	else
		grafana-cli --homepath /usr/share/grafana "$@"
	fi
}

install_grafana() {
	if ! command -v grafana-server >/dev/null 2>&1; then
		printf 'installing Grafana OSS from the official rpm.grafana.com repository\n'
		cat >/etc/yum.repos.d/grafana.repo <<'EOF'
[grafana]
name=grafana
baseurl=https://rpm.grafana.com
repo_gpgcheck=1
enabled=1
gpgcheck=1
gpgkey=https://rpm.grafana.com/gpg.key
sslverify=1
sslcacert=/etc/pki/tls/certs/ca-bundle.crt
EOF
		dnf install -y grafana
	fi

	# The packaged CLI needs the homepath to find its config defaults when
	# run outside /usr/share/grafana; without it, plugin commands abort with
	# "Could not find config defaults". Newer packages ship `grafana cli`,
	# older ones only `grafana-cli`.
	if ! grafana_cli plugins ls 2>/dev/null | grep -q frser-sqlite-datasource; then
		grafana_cli plugins install frser-sqlite-datasource
	fi

	# Grafana 12+ ships Prometheus as an externalized plugin that its
	# background installer fetches at startup as the grafana user. The
	# root-run install above leaves the plugins directory root-owned, which
	# makes that installer fail with "permission denied" and leaves the
	# VictoriaMetrics datasource without a plugin, so install it here and
	# hand the directory back to grafana.
	if [[ "${WITH_VICTORIA_METRICS}" == "true" ]] && ! grafana_cli plugins ls 2>/dev/null | grep -q '^prometheus '; then
		grafana_cli plugins install prometheus || printf 'prometheus plugin install skipped (bundled on this Grafana or catalog unreachable)\n'
	fi
	chown -R grafana:grafana /var/lib/grafana/plugins

	mkdir -p "${GRAFANA_PROVISIONING_DIR}/datasources" "${GRAFANA_PROVISIONING_DIR}/dashboards" "${GRAFANA_DASHBOARD_DIR}"
	install -m 0644 "${SCRIPT_DIR}/grafana/provisioning/datasources/telemetry.yaml" "${GRAFANA_PROVISIONING_DIR}/datasources/telemetry.yaml"
	if [[ "${WITH_VICTORIA_METRICS}" == "true" ]]; then
		install -m 0644 "${SCRIPT_DIR}/grafana/provisioning/datasources/victoria-metrics.yaml" "${GRAFANA_PROVISIONING_DIR}/datasources/victoria-metrics.yaml"
	fi
	install -m 0644 "${SCRIPT_DIR}/grafana/provisioning/dashboards/telemetry.yaml" "${GRAFANA_PROVISIONING_DIR}/dashboards/telemetry.yaml"
	install -m 0644 "${SCRIPT_DIR}/grafana/dashboards/gentle-ai-usage.json" "${GRAFANA_DASHBOARD_DIR}/gentle-ai-usage.json"

	# Served at /grafana/ behind Apache (deploy/telemetry/apache/telemetry-vhost.conf.tmpl),
	# on the same domain, so no separate port is exposed publicly.
	# Apache proxies /grafana/ to loopback; never expose port 3000 itself.
	set_ini_kv "${GRAFANA_INI}" server http_addr 127.0.0.1
	set_ini_kv "${GRAFANA_INI}" server root_url "%(protocol)s://%(domain)s/grafana/"
	set_ini_kv "${GRAFANA_INI}" server serve_from_sub_path true
	# frser-sqlite-datasource v3+ requires this to open a local filesystem
	# path instead of only a bundled/uploaded file.
	set_ini_kv "${GRAFANA_INI}" plugin.frser-sqlite-datasource allow_local_mode true
	# This box already runs cPanel and Docker on 3.6 GiB of RAM; Grafana's
	# background reporting/update checks are pure overhead here.
	set_ini_kv "${GRAFANA_INI}" analytics reporting_enabled false
	set_ini_kv "${GRAFANA_INI}" analytics check_for_updates false

	# Grafana ships with a default admin/admin login: generate a random
	# password and lock the account down in grafana.ini before Grafana
	# ever starts, so admin/admin is never reachable, not even for one
	# request. Grafana only seeds [security] admin_user/admin_password
	# into its own database on that very first startup — on a re-run
	# against an already-initialized Grafana, this does not rotate the
	# live password; use `grafana cli --homepath /usr/share/grafana admin reset-admin-password` for that.
	if [[ ! -f "${GRAFANA_ADMIN_PASSWORD_FILE}" ]]; then
		umask 0177
		openssl rand -base64 24 >"${GRAFANA_ADMIN_PASSWORD_FILE}"
		umask 0022
	fi
	chmod 0600 "${GRAFANA_ADMIN_PASSWORD_FILE}"
	set_ini_kv "${GRAFANA_INI}" security admin_user gentle
	set_ini_kv "${GRAFANA_INI}" security admin_password "$(cat "${GRAFANA_ADMIN_PASSWORD_FILE}")"
	set_ini_kv "${GRAFANA_INI}" security disable_gravatar true
	set_ini_kv "${GRAFANA_INI}" auth.anonymous enabled false
	set_ini_kv "${GRAFANA_INI}" users allow_sign_up false

	# The collector runs SQLite in journal_mode=WAL (see storage.go): an
	# external read-only connection, like Grafana's, no longer blocks the
	# collector's single writer while it holds a read lock. WAL creates
	# -wal/-shm sidecar files next to the database, so a second, read-only
	# process now needs read access to three files, not one: grant
	# Grafana's system user read access to them via a POSIX ACL rather
	# than group membership, since gentle-telemetry:gentle-telemetry is
	# not a group grafana belongs to.
	dnf install -y acl >/dev/null 2>&1 || true
	# STATE_DIR is a real directory owned by the static gentle-telemetry
	# user (not a DynamicUser symlink into /var/lib/private), so the ACL
	# only needs to land on it and on the database files, never on an
	# ancestor. Granting Grafana access anywhere under /var/lib/private
	# would widen that directory past the exactly-0700 mode systemd
	# requires for its own DynamicUser bookkeeping and would make other
	# DynamicUser units refuse to (re)start.
	setfacl -m u:grafana:rx "${STATE_DIR}"
	# Default ACL so a -wal/-shm sidecar created on the next start inherits
	# read access without rerunning this installer. A WAL checkpoint does
	# not remove these files; SQLite only removes them when the last
	# connection to the database closes cleanly, and recreates them on the
	# next open (e.g. after gentle-telemetry.service restarts). This ACL
	# applies to every file later created directly under STATE_DIR, not
	# only the three SQLite files below; do not use this directory as a
	# general scratch space without accounting for that. See
	# docs/telemetry-collector.md#grafana-setup for the full detail on how
	# this interacts with SQLite recreating the sidecars.
	setfacl -d -m u:grafana:r "${STATE_DIR}"
	for db_file in events.sqlite events.sqlite-wal events.sqlite-shm; do
		if [[ -f "${STATE_DIR}/${db_file}" ]]; then
			setfacl -m u:grafana:r "${STATE_DIR}/${db_file}"
		fi
	done

	# Grafana is a Go binary writing its logs to stdout/stderr, so the same
	# journald-restart breakage that needs RestartForceExitStatus=SIGPIPE in
	# the units above applies here. Its unit belongs to the Grafana RPM, so
	# the setting goes in a drop-in that install.sh owns instead.
	# RestartSec=5s matches our units: Grafana's own unit restarts 100ms
	# after a failure with StartLimitBurst=5 per 10s, so a journald that
	# flaps would exhaust the start limit and leave Grafana down for good.
	mkdir -p "${GRAFANA_DROPIN_DIR}"
	printf '[Service]\nRestartForceExitStatus=SIGPIPE\nRestartSec=5s\n' >"${GRAFANA_SIGPIPE_DROPIN}"
	chmod 0644 "${GRAFANA_SIGPIPE_DROPIN}"

	systemctl daemon-reload
	# daemon-reload exits 0 even when it cannot apply a drop-in, so check
	# the setting systemd actually holds before enabling anything. systemd
	# prints the signal by name or by number depending on version.
	local grafana_force_exit
	grafana_force_exit="$(systemctl show grafana-server -p RestartForceExitStatus --value)" || true
	case "${grafana_force_exit}" in
	*PIPE* | 13) ;;
	*)
		printf 'error: grafana-server did not pick up %s: RestartForceExitStatus=%s (expected PIPE, SIGPIPE, or 13), so Grafana would stay down after a SIGPIPE instead of restarting. Fix or remove the drop-in, run systemctl daemon-reload, and re-run this script; grafana-server was not enabled or started.\n' \
			"${GRAFANA_SIGPIPE_DROPIN}" "${grafana_force_exit}" >&2
		exit 1
		;;
	esac
	systemctl enable --now grafana-server
	printf 'Grafana admin password: %s (root-only 0600); admin_user is "gentle". Change it via Administration -> Users if this is a first install.\n' "${GRAFANA_ADMIN_PASSWORD_FILE}"
	printf 'Grafana installed; it will be reachable at /grafana/ once the vhost blocks below are applied. Panel guide: docs/telemetry-collector.md#grafana-dashboards.\n'
}

if [[ "${WITH_GRAFANA}" == "true" ]]; then
	install_grafana
fi

mkdir -p /var/log/gentle-telemetry

# detect_vhost_address looks for an existing IPv4-bound :443 vhost in
# ${APACHE_INCLUDE_FILE} and prints the first address it finds, or "*" if
# the file is missing or has none. On a cPanel/WHM box, Apache selects a
# name-based vhost only among the vhosts bound to the address a request
# arrived on, so matching that existing address (rather than "*") is what
# makes the rendered blocks actually reachable — see the comment in
# apache/telemetry-vhost.conf.tmpl.
detect_vhost_address() {
	local include_file="$1" detected
	if [[ -f "${include_file}" ]]; then
		detected="$(grep -oE '<VirtualHost[[:space:]]+[0-9]+(\.[0-9]+){3}:443>' "${include_file}" 2>/dev/null |
			head -n1 | grep -oE '[0-9]+(\.[0-9]+){3}')"
		if [[ -n "${detected}" ]]; then
			printf '%s' "${detected}"
			return
		fi
	fi
	printf '*'
}

if [[ -n "${DOMAIN}" ]]; then
	if [[ -n "${ADDRESS}" ]]; then
		printf 'binding the rendered vhost blocks to %s (from --address)\n' "${ADDRESS}"
	else
		ADDRESS="$(detect_vhost_address "${APACHE_INCLUDE_FILE}")"
		if [[ "${ADDRESS}" == "*" ]]; then
			printf 'binding the rendered vhost blocks to "*": no IPv4-bound :443 vhost found in %s (pass --address to override)\n' "${APACHE_INCLUDE_FILE}"
		else
			printf 'binding the rendered vhost blocks to %s: matched an existing :443 vhost in %s\n' "${ADDRESS}" "${APACHE_INCLUDE_FILE}"
		fi
	fi
	sed -e "s/__DOMAIN__/${DOMAIN}/g" -e "s/__ADDRESS__/${ADDRESS}/g" "${SCRIPT_DIR}/apache/telemetry-vhost.conf.tmpl" >"${RENDERED_VHOST}"
	chmod 0600 "${RENDERED_VHOST}"
	# The :80 block's DocumentRoot and Certbot's --webroot both need this
	# directory to exist before httpd is reloaded with the block appended.
	install -d -m 0755 /var/www/gentle-telemetry-acme
	printf 'rendered the vhost template for %s to %s\n' "${DOMAIN}" "${RENDERED_VHOST}"
	print_domain="${DOMAIN}"
else
	printf 'no --domain given: render %s/apache/telemetry-vhost.conf.tmpl yourself (substitute __DOMAIN__ for the real hostname) before following the steps below.\n' "${SCRIPT_DIR}"
	print_domain="<domain>"
	RENDERED_VHOST="<rendered-vhost-file>"
fi

# This script never edits ${APACHE_INCLUDE_FILE} itself: only the operator
# appends to it, backing it up first, and only the :80 block before the
# certificate exists (Certbot's webroot check needs that block's ACME
# exception reachable) — the :443 block references certificate files that
# do not exist yet, so appending it first would fail apachectl configtest.
cat <<EOF

Next steps (not run by this script), in order:

1. DNS: create an A record for ${print_domain} at your registrar, pointing
   at this VPS's IP. Confirm with: dig +short ${print_domain}

2. Issue the certificate — the :80 block must exist and be live before
   Certbot's webroot check can pass, so append it, reload, THEN certbot,
   THEN append the :443 block:

     cp -a ${APACHE_INCLUDE_FILE} ${APACHE_INCLUDE_FILE}.bak-\$(date +%Y%m%dT%H%M%SZ)
     sed -n '/# --- BEGIN :80 VHOST ---/,/# --- END :80 VHOST ---/p' ${RENDERED_VHOST} >> ${APACHE_INCLUDE_FILE}
     apachectl configtest
     systemctl reload httpd
     certbot certonly --webroot -w /var/www/gentle-telemetry-acme -d ${print_domain}

     cp -a ${APACHE_INCLUDE_FILE} ${APACHE_INCLUDE_FILE}.bak-\$(date +%Y%m%dT%H%M%SZ)
     sed -n '/# --- BEGIN :443 VHOST ---/,/# --- END :443 VHOST ---/p' ${RENDERED_VHOST} >> ${APACHE_INCLUDE_FILE}

3. Apply and verify the full config:

     apachectl configtest
     systemctl reload httpd

4. Confirm it's live:

     curl -I https://${print_domain}/healthz

done. gentle-telemetry is listening on 127.0.0.1:18181 (see ${UNIT_DIR}/gentle-telemetry.service).
EOF
