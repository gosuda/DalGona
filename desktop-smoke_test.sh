#!/usr/bin/env bash
set -euo pipefail
root=$(dirname "$(realpath "$0")")
work=$(mktemp -d)
trap 'rm -rf -- "${work:?missing scratch directory}"' EXIT
trap 'exit 1' INT TERM
cat > "$work/go" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
trap 'exit 1' INT TERM
case "$*" in
    'env GOOS') echo darwin ;;
    'env GOARCH') echo arm64 ;;
    'test '*) printf '%s\n' "${DALGONA_EVIDENCE_HOST:-none}" > smoke-host ;;
    *) exec "$REAL_GO" "$@" ;;
esac
EOF
printf '%s\n' '#!/usr/bin/env bash' 'echo Darwin' > "$work/sw_vers"
chmod +x "$work/go" "$work/sw_vers"
export REAL_GO
REAL_GO=$(command -v go)
export PATH="$work:$PATH" LANG=C DALGONA_HOST_GPU=gpu DALGONA_HOST_DRIVER=driver DALGONA_INPUT_METHOD=input DALGONA_HOST_UPDATES=updates
unset DALGONA_IMAGE_DIGEST
if just --justfile "$root/justfile" --working-directory "$work" desktop-smoke appkit > "$work/log" 2>&1; then
    exit 1
fi
grep -F 'no platform evidence record; record these facts: installation image digest' "$work/log"
test ! -e "$work/dist/desktop-smoke-darwin-arm64-appkit.host.json"
grep -Fx none "$work/smoke-host"
