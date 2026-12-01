#!/bin/bash
set -euo pipefail
work=$(mktemp -d /tmp/djprobe.XXXXXX)
trap 'if [[ -n "${child:-}" ]]; then kill "$child" 2>/dev/null || true; wait "$child" || true; fi; rm -rf "$work"' EXIT
swiftc -parse-as-library app/Sources/UpdateChecker.swift app/Tests/UpdateProbe/main.swift -o "$work/update"
"$work/update"
swiftc app/Sources/{Models,RoutingModels,UnixSocketURLProtocol,APIClient}.swift app/Tests/APIProbe/*.swift -o "$work/api"
(cd backend && go build -o "$work/server" ./cmd/djonehub-macos)
export DJONEHUB_APP_TOKEN="$(uuidgen)"
HOME="$work" "$work/server" -listen "unix:$work/api.sock" > "$work/server.log" 2>&1 &
child=$!
for _ in {1..100}; do
  if [[ -S "$work/api.sock" ]]; then break; fi
  sleep 0.1
done
"$work/api" "$work/api.sock"
