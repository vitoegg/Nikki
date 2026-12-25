#!/bin/sh

set -eu

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
REPO_ROOT=$(CDPATH= cd -- "$SCRIPT_DIR/../.." && pwd)
MAKEFILE_PATH="${MAKEFILE_PATH:-$REPO_ROOT/mihomo-meta/Makefile}"
TRIM_SCRIPT="${TRIM_SCRIPT:-$REPO_ROOT/mihomo-meta/trim.go}"
MIHOMO_REPO="MetaCubeX/mihomo"
GH_TOKEN="${GH_TOKEN:-}"
MAX_SIZE_BYTES="${MAX_SIZE_BYTES:-30000000}"
SOURCE_DIR=""

usage() {
	echo "Usage: sh maint/scripts/verify-mihomo-trim.sh [--source-dir <dir>] [--max-size-bytes <bytes>]" >&2
	exit 1
}

while [ "$#" -gt 0 ]; do
	case "$1" in
		--source-dir)
			[ "$#" -ge 2 ] || usage
			SOURCE_DIR="$2"
			shift 2
			;;
		--max-size-bytes)
			[ "$#" -ge 2 ] || usage
			MAX_SIZE_BYTES="$2"
			shift 2
			;;
		*)
			usage
			;;
	esac
done

[ -f "$MAKEFILE_PATH" ] || {
	echo "Missing Makefile: $MAKEFILE_PATH" >&2
	exit 1
}
[ -f "$TRIM_SCRIPT" ] || {
	echo "Missing trim script: $TRIM_SCRIPT" >&2
	exit 1
}
command -v go >/dev/null 2>&1 || {
	echo "go toolchain not found in PATH" >&2
	exit 1
}

version=$(awk -F':=' '/^[[:space:]]*PKG_SOURCE_VERSION:=/{print $2; exit}' "$MAKEFILE_PATH" | tr -d ' \t\r\n')
tags=$(awk -F':=' '/^[[:space:]]*GO_PKG_TAGS:=/{print $2; exit}' "$MAKEFILE_PATH" | tr -d ' \t\r\n')
[ -n "$version" ] || {
	echo "Unable to read PKG_SOURCE_VERSION from $MAKEFILE_PATH" >&2
	exit 1
}

work_dir=$(mktemp -d "${TMPDIR:-/tmp}/nikki-mihomo-verify.XXXXXX")
http_pid=""
mihomo_pid=""
cleanup() {
	[ -z "$mihomo_pid" ] || kill "$mihomo_pid" >/dev/null 2>&1 || true
	[ -z "$http_pid" ] || kill "$http_pid" >/dev/null 2>&1 || true
	rm -rf "$work_dir"
}
trap cleanup EXIT INT TERM

src_work="$work_dir/src"
mkdir -p "$src_work"

if [ -n "$SOURCE_DIR" ]; then
	[ -d "$SOURCE_DIR" ] || {
		echo "Source directory not found: $SOURCE_DIR" >&2
		exit 1
	}
	cp -R "$SOURCE_DIR"/. "$src_work"
else
	tarball="$work_dir/source.tar.gz"
	url="https://api.github.com/repos/${MIHOMO_REPO}/tarball/${version}"
	echo "[verify] downloading ${MIHOMO_REPO}@${version}"
	if [ -n "$GH_TOKEN" ]; then
		curl -fsSL --retry 3 --retry-delay 5 -H "Authorization: Bearer ${GH_TOKEN}" "$url" -o "$tarball"
	else
		curl -fsSL --retry 3 --retry-delay 5 "$url" -o "$tarball"
	fi
	untar_dir="$work_dir/untar"
	mkdir -p "$untar_dir"
	tar -xzf "$tarball" -C "$untar_dir"
	extracted=$(find "$untar_dir" -mindepth 1 -maxdepth 1 -type d | head -n 1 || true)
	[ -n "$extracted" ] || {
		echo "Failed to extract upstream tarball" >&2
		exit 1
	}
	cp -R "$extracted"/. "$src_work"
fi

rm -rf "$src_work/rules/logic_test"

echo "[verify] running protocol trim pass 1"
go run "$TRIM_SCRIPT" "$src_work"
snapshot_1="$work_dir/snap1"
(cd "$src_work" && find adapter listener component/generator transport/kcptun transport/restls transport/jls -type f | LC_ALL=C sort | xargs cksum) > "$snapshot_1"

echo "[verify] running protocol trim pass 2 (idempotency)"
go run "$TRIM_SCRIPT" "$src_work"
snapshot_2="$work_dir/snap2"
(cd "$src_work" && find adapter listener component/generator transport/kcptun transport/restls transport/jls -type f | LC_ALL=C sort | xargs cksum) > "$snapshot_2"
diff -u "$snapshot_1" "$snapshot_2"

ldflags="-s -w -X github.com/metacubex/mihomo/constant.Version=${version}"
amd64_bin="$work_dir/mihomo-linux-amd64"
echo "[verify] compiling linux/amd64 (GOAMD64=v3) binary"
(
	cd "$src_work"
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 GOAMD64=v3 go build -trimpath -tags "$tags" -ldflags "$ldflags" -o "$amd64_bin" .
)

go version -m "$amd64_bin" | grep -Fq 'GOAMD64=v3' || {
	echo "Expected GOAMD64=v3 in linux/amd64 binary buildinfo" >&2
	exit 1
}

size_bytes=$(wc -c < "$amd64_bin" | tr -d ' \t\r\n')
echo "[verify] linux/amd64 binary size: ${size_bytes} bytes (limit: ${MAX_SIZE_BYTES} bytes)"
[ "$size_bytes" -le "$MAX_SIZE_BYTES" ] || {
	echo "Binary size ${size_bytes} exceeds limit ${MAX_SIZE_BYTES}" >&2
	exit 1
}

host_os=$(go env GOHOSTOS)
host_arch=$(go env GOHOSTARCH)
host_bin="$amd64_bin"
if [ "$host_os" != "linux" ] || [ "$host_arch" != "amd64" ]; then
	host_bin="$work_dir/mihomo-host"
	echo "[verify] compiling ${host_os}/${host_arch} host binary for runtime checks"
	(
		cd "$src_work"
		CGO_ENABLED=0 go build -trimpath -tags "$tags" -ldflags "$ldflags" -o "$host_bin" .
	)
fi

run_dir="$work_dir/run"
mkdir -p "$run_dir/providers/rule"

cat > "$run_dir/providers/rule/StrictAI.yaml" <<'EOF'
payload:
  - '+.openai.com'
EOF

cat > "$run_dir/config.yaml" <<'EOF'
redir-port: 17891
tproxy-port: 17892
mixed-port: 17890
allow-lan: false
mode: rule
find-process-mode: off
unified-delay: true
tcp-concurrent: true
log-level: error
profile:
  store-fake-ip: false
  store-selected: true
tun:
  enable: false
sniffer:
  enable: false
dns:
  enable: true
  prefer-h3: false
  listen: 127.0.0.1:21053
  ipv6: false
  enhanced-mode: fake-ip
  fake-ip-range: 198.18.0.1/16
  default-nameserver:
    - 119.29.29.29
  nameserver:
    - https://doh.pub/dns-query
proxies:
  - {name: 'SS-2022', type: ss, server: 127.0.0.1, port: 31080, cipher: 2022-blake3-aes-128-gcm, password: 'AAAAAAAAAAAAAAAAAAAAAA==', udp: true, udp-over-tcp: true, udp-over-tcp-version: 2}
  - {name: 'Trojan-WS', type: trojan, server: example.com, port: 443, password: 'secret', udp: true, sni: example.com, alpn: [http/1.1], client-fingerprint: ios, network: ws, ws-opts: {path: /ws, headers: {Host: example.com}}}
  - {name: 'AnyTLS-Node', type: anytls, server: example.com, port: 443, password: 'secret', udp: true, alpn: [h2, http/1.1], sni: example.com, client-fingerprint: ios}
  - {name: 'VLESS-Reality', type: vless, server: example.com, port: 443, uuid: '11111111-1111-1111-1111-111111111111', network: tcp, tls: true, udp: true, flow: xtls-rprx-vision, servername: example.com, client-fingerprint: chrome, reality-opts: {public-key: 'dGVzdHB1YmxpY2tleXRlc3RwdWJsaWNrZXl0ZXN0MTI', short-id: '0123456789abcdef'}}
  - {name: 'LOCAL', type: direct}
proxy-groups:
  - name: JPN
    type: fallback
    filter: ^(?=.*SS)(?!.*GCP)
    proxies: [SS-2022, Trojan-WS]
  - name: Network
    type: select
    proxies: [JPN, AnyTLS-Node, VLESS-Reality, LOCAL, DIRECT]
rule-providers:
  StrictAI:
    type: file
    behavior: domain
    path: ./providers/rule/StrictAI.yaml
rules:
  - IP-CIDR,198.18.0.1/32,REJECT-DROP,no-resolve
  - DST-PORT,22,DIRECT
  - RULE-SET,StrictAI,Network
  - MATCH,Network
EOF

echo "[verify] validating whitelisted profile with mihomo -t"
if ! test_out=$("$host_bin" -d "$run_dir" -t 2>&1); then
	printf '%s\n' "$test_out" >&2
	exit 1
fi

expect_reject() {
	label="$1"
	section="$2"
	entry="$3"
	neg_dir="$work_dir/neg-${label}"
	mkdir -p "$neg_dir"
	cat > "$neg_dir/config.yaml" <<EOF
${section}:
  - ${entry}
EOF
	if out=$("$host_bin" -d "$neg_dir" -t 2>&1); then
		echo "Expected trimmed build to reject ${label}, but config test succeeded" >&2
		exit 1
	fi
	case "$out" in
		*"unsupport proxy type"*|*"is disabled in this build"*)
			;;
		*)
			echo "Expected ${label} to be rejected by the trim, got: $out" >&2
			exit 1
			;;
	esac
}

echo "[verify] asserting non-whitelisted protocols and obfs plugins are rejected"
expect_reject "vmess" "proxies" "{name: 'n', type: vmess, server: 127.0.0.1, port: 443, uuid: '11111111-1111-1111-1111-111111111111', alterId: 0, cipher: auto}"
expect_reject "hysteria2" "proxies" "{name: 'n', type: hysteria2, server: 127.0.0.1, port: 443, password: 'p'}"
expect_reject "tuic" "proxies" "{name: 'n', type: tuic, server: 127.0.0.1, port: 443, uuid: '11111111-1111-1111-1111-111111111111', password: 'p'}"
expect_reject "wireguard" "proxies" "{name: 'n', type: wireguard, server: 127.0.0.1, port: 51820, ip: 10.0.0.2, private-key: 'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=', public-key: 'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA='}"
expect_reject "mieru" "proxies" "{name: 'n', type: mieru, server: 127.0.0.1, port: 443, transport: TCP, username: 'u', password: 'p'}"
expect_reject "sudoku" "proxies" "{name: 'n', type: sudoku, server: 127.0.0.1, port: 443, key: 'k'}"
expect_reject "restls" "proxies" "{name: 'n', type: ss, server: 127.0.0.1, port: 8388, cipher: aes-128-gcm, password: 'p', plugin: restls, plugin-opts: {host: example.com, password: 'p', version-hint: tls13}}"
expect_reject "jls" "proxies" "{name: 'n', type: ss, server: 127.0.0.1, port: 8388, cipher: aes-128-gcm, password: 'p', plugin: jls, plugin-opts: {host: example.com, username: 'u', password: 'p'}}"
expect_reject "kcptun" "proxies" "{name: 'n', type: ss, server: 127.0.0.1, port: 8388, cipher: aes-128-gcm, password: 'p', plugin: kcptun, plugin-opts: {key: 'k', crypt: aes}}"
expect_reject "smux" "proxies" "{name: 'n', type: ss, server: 127.0.0.1, port: 8388, cipher: aes-128-gcm, password: 'p', smux: {enabled: true}}"
expect_reject "inbound-vless" "listeners" "{name: 'in-vless', type: vless, port: 18443}"
expect_reject "inbound-hysteria2" "listeners" "{name: 'in-hy2', type: hysteria2, port: 18444}"

if command -v python3 >/dev/null 2>&1; then
	echo "[verify] running live loopback proxy & REST API forwarding check"
	live_dir="$work_dir/live"
	mkdir -p "$live_dir"
	ports=$(python3 - <<'PY'
import socket
s = []
for _ in range(3):
    sock = socket.socket()
    sock.bind(("127.0.0.1", 0))
    s.append(sock)
print(" ".join(str(x.getsockname()[1]) for x in s))
for x in s:
    x.close()
PY
)
	set -- $ports
	target_port="$1"
	mixed_port="$2"
	api_port="$3"

	python3 - "$target_port" <<'PY' &
import http.server, sys
port = int(sys.argv[1])
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b"nikki-trim-ok")
    def log_message(self, *args):
        pass
http.server.HTTPServer(("127.0.0.1", port), H).serve_forever()
PY
	http_pid=$!

	cat > "$live_dir/config.yaml" <<EOF
mixed-port: ${mixed_port}
external-controller: 127.0.0.1:${api_port}
secret: verify-secret
mode: rule
find-process-mode: off
log-level: error
proxies:
  - {name: 'LOCAL', type: direct}
rules:
  - MATCH,LOCAL
EOF

	"$host_bin" -d "$live_dir" >"$live_dir/core.log" 2>&1 &
	mihomo_pid=$!

	attempt=0
	ready=0
	while [ "$attempt" -lt 50 ]; do
		if curl -fsS --noproxy '*' "http://127.0.0.1:${target_port}/probe" >/dev/null 2>&1 && \
			curl -fsS --noproxy '*' -H "Authorization: Bearer verify-secret" "http://127.0.0.1:${api_port}/version" >/dev/null 2>&1; then
			ready=1
			break
		fi
		sleep 0.1
		attempt=$((attempt + 1))
	done
	[ "$ready" -eq 1 ] || {
		echo "Loopback target or mihomo external-controller failed to become ready" >&2
		cat "$live_dir/core.log" >&2 || true
		exit 1
	}

	resp=$(curl -fsS --proxy "http://127.0.0.1:${mixed_port}" "http://127.0.0.1:${target_port}/probe")
	[ "$resp" = "nikki-trim-ok" ] || {
		echo "Unexpected loopback proxy response: $resp" >&2
		exit 1
	}
fi

echo "[verify] all checks passed (${version}, ${size_bytes} bytes)"
