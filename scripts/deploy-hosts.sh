#!/usr/bin/env bash
# Sourced by Jenkins after configuration validation and the OA database upgrade.
set -euo pipefail
for host in "${hosts[@]}"; do
    echo "部署 $host"
    # Run this release's stop logic even on the first upgrade from a legacy host.
    { cat "$wxc_config_dir/.lb.conf"; printf '\n'; cat scripts/server.sh; } |
        ssh -o BatchMode=yes "$host" "cd '$app' && if [ -f .env ]; then bash -s -- stop; else test ! -s run/server.pid; fi"
    echo "同步 $host 的 OA 程序与配置"
    rsync -az --chmod=F755 -e 'ssh -o BatchMode=yes' bin/oa-server bin/migrate-operations "$host:$app/bin/"
    rsync -az --chmod=F755 -e 'ssh -o BatchMode=yes' scripts/server.sh "$host:$app/scripts/"
    rsync -az --chmod=F600 -e 'ssh -o BatchMode=yes' "$wxc_config_dir/.env" "$wxc_config_dir/.lb.conf" "$host:$app/"
    ssh -o BatchMode=yes "$host" "cd '$app' && bash scripts/server.sh start && bash scripts/server.sh status && printf '%s' '$rev' >.deployed-rev && printf '%s' '$wxc_config_version' >.deployed-config-version"
done
