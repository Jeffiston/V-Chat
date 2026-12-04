#!/usr/bin/env bash
# End-to-end test of network updates with real binaries:
#   * builds V-Chat 0.9.0 and 0.9.1 trusting a throwaway publisher key,
#   * node A runs 0.9.1, node B runs 0.9.0: B must download 0.9.1 from A,
#     verify it, replace its own program, restart and come back as 0.9.1,
#   * node C (0.9.0) runs the installer's check (--update-check) and must
#     end up with 0.9.1 on disk,
#   * node D is the portable zip of 0.9.0, unpacked and started without
#     --data: it must keep its data in its own folder (nothing in the user
#     profile), update itself to 0.9.1 in place and stay portable.
set -euo pipefail
cd "$(dirname "$0")/../.."
E2E_DIR="${E2E_DIR:-$(mktemp -d)}"
mkdir -p "$E2E_DIR"
cd "$E2E_DIR" && rm -rf A B C D D-home build key && mkdir -p A B C D D-home build && cd - >/dev/null

go run ./cmd/vchat-release keygen "$E2E_DIR/key" >"$E2E_DIR/keygen.out"
PUB=$(grep -E '^[A-Za-z0-9+/]{43}=$' "$E2E_DIR/keygen.out")
build() { # version platform-dir
  go build -ldflags "-X github.com/Jeffiston/V-Chat/internal/core.Version=$1 -X github.com/Jeffiston/V-Chat/internal/update.publisherKeyLD=$PUB" \
    -o "$E2E_DIR/build/vchat-$1" ./cmd/vchat
  go run ./cmd/vchat-release sign -force -key "$E2E_DIR/key" -version "$1" -platform "$(go env GOOS)-$(go env GOARCH)" "$E2E_DIR/build/vchat-$1" >/dev/null
}
build 0.9.0
build 0.9.1
install() { cp "$E2E_DIR/build/vchat-$1" "$2/vchat"; cp "$E2E_DIR/build/vchat-$1.sig" "$2/vchat.sig"; }
install 0.9.1 "$E2E_DIR/A"
install 0.9.0 "$E2E_DIR/B"
install 0.9.0 "$E2E_DIR/C"
go run ./cmd/vchat-release portable -out "$E2E_DIR/build/portable-0.9.0.zip" -name vchat "$E2E_DIR/build/vchat-0.9.0" >/dev/null
unzip -q "$E2E_DIR/build/portable-0.9.0.zip" -d "$E2E_DIR/D"
PD="$E2E_DIR/D/V-Chat"

allow=()
for ip in $(hostname -I 2>/dev/null || true); do
  [[ $ip == *.*.*.* ]] && allow+=(--allow-net "${ip%.*}.0/24")
done
cleanup() { pkill -f "$E2E_DIR/(A|B|D/V-Chat)/vchat" 2>/dev/null || true; }
trap cleanup EXIT
export VCHAT_UPDATE_JITTER=0s
"$E2E_DIR/A/vchat" --data "$E2E_DIR/A/data" --name A --ui-port 48921 --p2p-port 48931 --no-tray --background "${allow[@]}" >/dev/null 2>&1 &
"$E2E_DIR/B/vchat" --data "$E2E_DIR/B/data" --name B --ui-port 48922 --p2p-port 48932 --no-tray --background "${allow[@]}" >/dev/null 2>&1 &
# D gets an empty home: a portable copy must not write anything there.
HOME="$E2E_DIR/D-home" XDG_CONFIG_HOME="$E2E_DIR/D-home/.config" \
  "$PD/vchat" --name D --ui-port 48923 --p2p-port 48933 --no-tray --background "${allow[@]}" >/dev/null 2>&1 &

ping_version() { curl -s --noproxy '*' "http://127.0.0.1:$1/api/ping" | sed -n 's/.*"version":"\([^"]*\)".*/\1/p'; }
for _ in $(seq 1 90); do
  [[ "$(ping_version 48922)" == "0.9.1" && "$(ping_version 48923)" == "0.9.1" ]] && break
  sleep 1
done
echo "--- node B log"
grep -E "network updates|update:" "$E2E_DIR/B/data/vchat.log" | sed 's/^[0-9/]* [0-9:]* //'
v=$(ping_version 48922)
echo "node B now reports version: ${v:-<down>}"
[[ "$v" == "0.9.1" ]] || { echo "FAIL: B did not update"; exit 1; }
cmp -s "$E2E_DIR/B/vchat" "$E2E_DIR/A/vchat" || { echo "FAIL: B's program differs from A's"; exit 1; }
"$E2E_DIR/build/vchat-0.9.1" --version >/dev/null

echo "--- installer check on node C"
"$E2E_DIR/C/vchat" --data "$E2E_DIR/C/data" --update-check 8s "${allow[@]}"
cmp -s "$E2E_DIR/C/vchat" "$E2E_DIR/A/vchat" || { echo "FAIL: C was not updated"; exit 1; }
echo "--- portable node D log"
grep -E "portable|network updates|update:" "$PD/data/vchat.log" | sed 's/^[0-9/]* [0-9:]* //'
v=$(ping_version 48923)
echo "node D now reports version: ${v:-<down>}"
[[ "$v" == "0.9.1" ]] || { echo "FAIL: portable D did not update"; exit 1; }
cmp -s "$PD/vchat" "$E2E_DIR/A/vchat" || { echo "FAIL: D's program differs from A's"; exit 1; }
grep -Eq '"version": *"0.9.1"' "$PD/vchat.sig" || { echo "FAIL: D's signature was not updated"; exit 1; }
[[ -f "$PD/data/identity.key" && -f "$PD/data/vchat.db" ]] || { echo "FAIL: D's data is not in its folder"; exit 1; }
[[ $(grep -c "portable: data in $PD/data" "$PD/data/vchat.log") -ge 2 ]] || { echo "FAIL: D was not portable both before and after the update"; exit 1; }
[[ -z "$(ls -A "$E2E_DIR/D-home")" ]] || { echo "FAIL: portable D wrote to the user profile:"; find "$E2E_DIR/D-home"; exit 1; }
token=$(sed -n 's/.*"uiToken": *"\([^"]*\)".*/\1/p' "$PD/data/config.json")
curl -s --noproxy '*' -H "X-Vchat-Token: $token" http://127.0.0.1:48923/api/me | grep -q '"portable":true' ||
  { echo "FAIL: D's UI does not report portable mode"; exit 1; }

echo "PASS: B updated itself over the network and restarted as 0.9.1; C's installer check installed 0.9.1;"
echo "      portable D kept its data in its folder and updated itself in place to 0.9.1"
