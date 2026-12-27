#!/usr/bin/env bash
# Baut dist/pxekvm-setup-<version>.sh (alles in einer Datei für den Proxmox-Host)
# und dist/pxekvm-<version>.tar.gz (für eine vorhandene VM)
set -euo pipefail
cd "$(dirname "$0")/.."
VERSION=${1:-dev}
IPXE=v2.0.0
IPXE_COMMIT=12798ec29aa8a64d8675c4378b99f5fe28447afb
IPXE_SHA=01a526d4cc791fc30362259c609d6c506cc64a7bdff51b9a5eb788354e17eee1
WIMBOOT=v2.9.0
WIMBOOT_SHA=5f067ccdc4d084d5bf77b6c853bd0f8402dfc2b4cd1b103d358993ae97fae8e3

rm -rf dist
out=dist/pxekvm
mkdir -p "$out"/{bin,lib/agent,lib/ipxe/arm64} dist/tmp

(cd web && npm ci --no-audit --no-fund && npm run build)

export CGO_ENABLED=0
flags=(-trimpath -ldflags "-s -w -X main.version=$VERSION")
GOOS=linux GOARCH=amd64 go build "${flags[@]}" -o "$out/bin/pxekvm-server" ./cmd/pxekvm-server
for arch in amd64 arm64; do
  GOOS=linux GOARCH=$arch go build "${flags[@]}" -o "$out/lib/agent/pxekvm-agent-$arch" ./cmd/pxekvm-agent
done

curl -fsSL -o dist/tmp/ipxe.tgz "https://github.com/ipxe/ipxe/releases/download/$IPXE/ipxeboot.tar.gz"
echo "$IPXE_SHA  dist/tmp/ipxe.tgz" | sha256sum -c -
curl -fsSL -o "$out/lib/ipxe/wimboot" "https://github.com/ipxe/wimboot/releases/download/$WIMBOOT/wimboot"
echo "$WIMBOOT_SHA  $out/lib/ipxe/wimboot" | sha256sum -c -
tar -xzf dist/tmp/ipxe.tgz -C dist/tmp
src=dist/tmp/ipxeboot
# Die BIOS-Variante braucht ein eingebautes Startskript, deshalb wird sie selbst gebaut.
git clone -q --depth 1 --branch "$IPXE" -c advice.detachedHead=false https://github.com/ipxe/ipxe dist/tmp/ipxe-src
[ "$(git -C dist/tmp/ipxe-src rev-parse HEAD)" = "$IPXE_COMMIT" ] || { echo "Unerwarteter iPXE-Stand"; exit 1; }
# Bild und Farben für das Startmenü, in der BIOS-Variante sonst abgeschaltet
printf '#define CONSOLE_CMD\n#define IMAGE_PNG\n#define POWEROFF_CMD\n#define REBOOT_CMD\n' > dist/tmp/ipxe-src/src/config/local/general.h
printf '#define CONSOLE_FRAMEBUFFER\n' > dist/tmp/ipxe-src/src/config/local/console.h
make -s -C dist/tmp/ipxe-src/src -j"$(nproc)" bin/undionly.kpxe EMBED="$PWD/deploy/undionly.ipxe" > dist/tmp/ipxe-build.log 2>&1 \
  || { tail -30 dist/tmp/ipxe-build.log; exit 1; }
cp dist/tmp/ipxe-src/src/bin/undionly.kpxe "$out/lib/ipxe/"
cp "$src"/x86_64-sb/{snponly.efi,snponly-shim.efi} "$out/lib/ipxe/"
cp "$src"/arm64-sb/{snponly.efi,snponly-shim.efi} "$out/lib/ipxe/arm64/"
cat > "$out/lib/ipxe/QUELLEN.txt" <<TXT
iPXE $IPXE (GPLv2+): https://github.com/ipxe/ipxe
  undionly.kpxe selbst gebaut mit deploy/undionly.ipxe als EMBED, dazu CONSOLE_CMD und IMAGE_PNG
wimboot $WIMBOOT (GPLv2+): https://github.com/ipxe/wimboot
TXT

cp deploy/install-agent.sh "$out/lib/agent/"
cp deploy/install.sh deploy/pxekvm-server.service "$out/"
echo "$VERSION" > "$out/VERSION"
tar -C dist --owner=0 --group=0 -czf "dist/pxekvm-$VERSION.tar.gz" pxekvm
{ cat deploy/setup.sh; echo __PAKET__; cat "dist/pxekvm-$VERSION.tar.gz"; } > "dist/pxekvm-setup-$VERSION.sh"
(cd dist && for f in "pxekvm-$VERSION.tar.gz" "pxekvm-setup-$VERSION.sh"; do sha256sum "$f" > "$f.sha256"; done)
rm -rf dist/tmp
ls -la dist/*.tar.gz dist/*.sh
