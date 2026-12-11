#!/usr/bin/env bash
# Build the UGOS Pro package (.upk) for both architectures. Requires: node 20+, go, ugcli (on PATH or $UGCLI).
# Run on Linux: ugcli needs real Unix file modes in the package.
set -euo pipefail
cd "$(dirname "$0")/.."
BUILD="${1:-1}"
UGCLI="${UGCLI:-ugcli}"

echo "==> frontend"
(cd frontend && npm install --no-audit --no-fund && npm run build)
rm -rf rootfs_common/www && mkdir -p rootfs_common/www
cp -r frontend/dist/. rootfs_common/www/
rm -f rootfs_common/www/index.html.gz rootfs_common/www/assets/*.gz   # not needed in the package

echo "==> backend"
for arch in amd64 arm64; do
  (cd backend && CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -ldflags="-s -w" \
     -o ../rootfs_$arch/bin/nas_ssh_console .)
  chmod 0755 rootfs_$arch/bin/nas_ssh_console
done

echo "==> package"
find rootfs_common -type d -exec chmod 0755 {} + ; find rootfs_common -type f -exec chmod 0644 {} +
"$UGCLI" check
"$UGCLI" pack --arch all --build "$BUILD"
ls -la build_dir/pkgs/upk/
