#!/usr/bin/env bash
# Jenkins also streams this script for the first stop, before replacing any files.
set -euo pipefail
if [[ -n "${BASH_SOURCE[0]:-}" ]]; then
    cd "$(dirname "${BASH_SOURCE[0]}")/.."
    source .lb.conf
fi
umask 077
pidfile=run/server.pid
binary="$PWD/bin/oa-server"
set -a
source .env
if [[ -f .env.host ]]; then source .env.host; fi
set +a
[[ "$HTTP_ADDR" == ":8099" ]] || { echo 'OA 端口应为 :8099' >&2; exit 1; }

running() {
    [[ -s "$pidfile" ]] || return 1
    pid=$(cat "$pidfile")
    [[ "$pid" =~ ^[1-9][0-9]*$ ]] || exit 1
    kill -0 "$pid" 2>/dev/null || return 1
    if [[ "/proc/$pid/exe" -ef "$binary" ]]; then return 0; fi
    # A previous deployment may already have replaced the running executable.
    local argv0
    if [[ "$(readlink "/proc/$pid/exe")" == "$PWD/bin/"*" (deleted)" &&
          "$(readlink "/proc/$pid/cwd")" == "$PWD" &&
          "$(cat "/proc/$pid/comm")" == "oa-server" ]] &&
       IFS= read -r -d '' argv0 <"/proc/$pid/cmdline" && [[ "$argv0" == "$binary" ]]; then
        return 0
    fi
    echo 'PID 与 OA 进程不匹配，停止操作' >&2
    exit 1
}

lb() {
    [[ "$LB_NAT" == on && -x "$FIREWALL_SCRIPT" && -n "$LB_BACKUP_HOST" && -n "$LB_BACKUP_PORT" ]] ||
        { echo 'OA 摘流配置不可用' >&2; exit 1; }
    echo "OA LB $1 8099"
    "$FIREWALL_SCRIPT" "$1" 8099 "$LB_BACKUP_HOST" "$LB_BACKUP_PORT"
}

healthy() {
    curl -fsS --max-time 3 http://127.0.0.1:8099/health 2>/dev/null | grep -q '"status":"ok"'
}

stop() {
    if ! running; then
        if healthy; then echo 'OA 端口有服务但未找到对应 PID' >&2; exit 1; fi
        return 0
    fi
    lb nat
    echo "停止 OA，PID $pid"
    kill -TERM "$pid"
    for ((i=0; i<30; i++)); do
        if ! kill -0 "$pid" 2>/dev/null; then return 0; fi
        sleep 1
    done
    echo 'OA 停止超时，保持摘流' >&2
    return 1
}

start() {
    if running; then healthy && lb unat; return; fi
    mkdir -p run logs
    if [[ -s logs/server.log ]]; then mv logs/server.log "logs/server.$(date +%Y%m%d%H%M%S).$$.log"; fi
    nohup "$binary" </dev/null >>logs/server.log 2>&1 &
    pid=$!
    echo "$pid" > "$pidfile"
    for ((i=0; i<60; i++)); do
        kill -0 "$pid" 2>/dev/null || break
        if healthy; then
            echo "OA 已就绪，PID $pid"
            lb unat
            return 0
        fi
        sleep 1
    done
    echo 'OA 启动失败，保持摘流，请检查 logs/server.log' >&2
    return 1
}

case "${1:-}" in
    start) start ;;
    stop) stop ;;
    restart) stop; start ;;
    status) running && healthy && echo "OA 正常，PID $pid" ;;
    *) echo 'usage: server.sh start|stop|restart|status' >&2; exit 2 ;;
esac
