#!/usr/bin/env bash
# Fast developer iteration helper: build a static linux/amd64 PocketContext Flow
# binary (default: ./examples/lead-triage) and PUT it to a one-time Drop upload
# URL (from builder.build_upload or builder.upload_link).
# Never prints the upload URL or token.
set -euo pipefail
cd "$(dirname "$0")/.."

usage() {
  echo "usage: scripts/drop-dev-push.sh <upload-url> [--skip-ui] [--pkg ./examples/lead-triage] [--host HOST]" >&2
  exit 2
}

[[ $# -ge 1 ]] || usage
upload_url="$1"
shift

skip_ui=0
pkg="./examples/lead-triage"
curl_args=(-fsS)

while [[ $# -gt 0 ]]; do
  case "$1" in
    --skip-ui) skip_ui=1; shift ;;
    --pkg) pkg="$2"; shift 2 ;;
    --host) curl_args+=(-H "Host: $2"); shift 2 ;;
    -h|--help) usage ;;
    *) usage ;;
  esac
done

case "$upload_url" in
  https://*/*|http://127.0.0.1:*/*|http://localhost:*/*) ;;
  *) echo "upload URL must be https://... or loopback http://127.0.0.1:..." >&2; exit 2 ;;
esac

if [[ "$skip_ui" != "1" ]]; then
  make ui >&2
fi

mkdir -p bin
binary="bin/$(basename "$pkg")-linux-amd64"
CGO_ENABLED=0 go run "$pkg" --validate >/dev/null
CGO_ENABLED=0 go run "$pkg" --drop-manifest >/dev/null
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o "$binary" "$pkg" >&2
ls -lh "$binary" >&2

curl "${curl_args[@]}" -T "$binary" "$upload_url"
echo
