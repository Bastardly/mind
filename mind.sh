#!/usr/bin/env bash
# Run the mind in Docker from this folder. Mirrors the native `mind` CLI:
#   ./mind.sh up | start | stop | restart | status | logs | down | build
#   ./mind.sh agent add <name> [--color #hex] [--project s_…]
#   ./mind.sh <any other mind command>   (agent list/rotate/revoke/refresh, backup, export …)
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")"
export MSYS_NO_PATHCONV=1 # Git Bash on Windows: don't rewrite /app/... paths

# compose.yaml runs the container as ${UID}:${GID} so files in data/ and agents/ stay yours.
# UID/GID in .env win. Git Bash on Windows reports made-up ids (e.g. 4096) that Docker Desktop's
# bind mounts don't map to anything, so use 1000 there to match the files the container created.
ids=()
if ! grep -qsE '^(UID|GID)=' .env; then
	case "$(uname -s)" in
	MINGW* | MSYS* | CYGWIN*) ids=(UID=1000 GID=1000) ;;
	*) ids=(UID="$(id -u)" GID="$(id -g)") ;;
	esac
fi

compose() { env ${ids[@]+"${ids[@]}"} docker compose "$@"; }
running() { [ -n "$(compose ps -q --status running mind 2>/dev/null)" ]; }

usage() {
	cat <<'EOF'
Usage: ./mind.sh <command>

Server (Docker):
  up            build the image and start the server (use after code changes)
  start         start the server
  stop          stop the server
  restart       restart the server
  status        show whether the server is running
  logs          follow the server logs (first run prints your UI token)
  down          stop and remove the container (data/ and agents/ are kept)
  build         rebuild the image without starting

mind commands (run inside the container):
  agent add <name> [--color #hex] [--project s_…]
  agent list | revoke <name> | rotate <name> | refresh <name>
  backup
  export <dir>  use a dir under ./data, e.g. ./data/export
EOF
}

cmd="${1:-help}"
case "$cmd" in
help | -h | --help) usage ;;
up)
	mkdir -p data agents
	compose up -d --build
	echo "mind is running at http://127.0.0.1:${MIND_PORT:-5179}  (./mind.sh logs for the first-run token)"
	;;
start)
	mkdir -p data agents
	compose up -d
	;;
stop) compose stop ;;
restart) compose restart ;;
status) compose ps -a mind ;;
logs) compose logs -f mind ;;
down) compose down ;;
build) compose build ;;
*)
	mkdir -p data agents
	if running; then
		tty=()
		[ -t 0 ] && [ -t 1 ] || tty=(-T)
		compose exec ${tty[@]+"${tty[@]}"} mind mind "$@"
	else
		compose run --rm --no-deps mind "$@"
	fi
	;;
esac
