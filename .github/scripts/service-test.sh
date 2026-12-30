#!/usr/bin/env bash
# Installs the server and a worker as systemd services, sees that they work and
# removes them. It changes the machine it runs on: it is for CI and throwaway
# containers. Usage: service-test.sh <fractal binary>
set -euo pipefail

fractal=$(realpath "$1")
url=http://127.0.0.1:8090
sudo=$([ "$(id -u)" = 0 ] || echo sudo)

wait_ready() { curl -fsS --retry 30 --retry-delay 1 --retry-all-errors "$url/readyz" >/dev/null; }
logged() { $sudo journalctl -u "$1" --no-pager | grep -qF -- "$2"; }
wait_log() {
	for _ in $(seq 30); do
		if logged "$1" "$2"; then return; fi
		sleep 1
	done
	echo "$1 never said $2" >&2
	return 1
}
field() { python3 -I -c 'import json, sys; print(json.load(sys.stdin)[sys.argv[1]])' "$1"; }

# A folder whose name systemd would read otherwise, if it were not escaped.
media='/srv/fractal test/100% $HOME "x"'
$sudo mkdir -p "$media"

$sudo "$fractal" service install serve --listen 127.0.0.1:8090 --browse-roots "$media"
$sudo "$fractal" service start serve
wait_ready
wait_log fractal 'fractal test/100% $HOME'
[ "$($sudo "$fractal" service status serve)" = 'fractal: running' ]
[ "$(ps -o user= -C fractal | head -1 | tr -d ' ')" = fractal ]

token=$(curl -fsS -X POST "$url/v1/auth:setup" -H 'Content-Type: application/json' \
	-d '{"username":"ci","password":"correct horse battery staple","serverName":"CI"}' | field accessToken)
registration=$(curl -fsS -X POST "$url/v1/workers?id=w_ci" -H "Authorization: Bearer $token" \
	-H 'Content-Type: application/json' -d '{"workerClass":"PERSISTENT"}' | field registrationToken)
$sudo "$fractal" service install worker --server "$url" --token "$registration"
if grep -qF "$registration" /etc/systemd/system/fractal-worker.service; then
	echo 'the token is in the unit' >&2
	exit 1
fi
$sudo "$fractal" service start worker
wait_log fractal-worker 'msg=registered'

# A service that dies is started again.
$sudo kill -KILL "$(systemctl show -p MainPID --value fractal)"
sleep 2
wait_ready

$sudo "$fractal" service stop worker
$sudo "$fractal" service stop serve
wait_log fractal-worker 'msg="worker stopped"'
wait_log fractal 'msg=stopped'
[ "$($sudo "$fractal" service status serve)" = 'fractal: stopped' ]

$sudo "$fractal" service uninstall worker
$sudo "$fractal" service uninstall serve
[ "$($sudo "$fractal" service status serve)" = 'fractal: not installed' ]
[ ! -e /opt/fractal ]
$sudo test -f /var/lib/fractal/fractal.db
