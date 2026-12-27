#!/usr/bin/env bash
# Installiert oder aktualisiert den PXE-KVM Server auf Debian 12/13 oder Ubuntu 24.04+.
# Aufruf im entpackten Release-Ordner: sudo bash install.sh
set -euo pipefail
cd "$(dirname "$0")"
[ "$(id -u)" = 0 ] || { echo "Bitte mit sudo ausführen."; exit 1; }
[ "$(dpkg --print-architecture)" = amd64 ] || { echo "Der Server braucht ein x86-64-System."; exit 1; }
[ -x bin/pxekvm-server ] || { echo "bin/pxekvm-server fehlt. Bitte das Release-Paket verwenden."; exit 1; }

export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
zip=7zip; apt-cache show 7zip >/dev/null 2>&1 || zip=p7zip-full
apt-get install -y -qq --no-install-recommends ca-certificates curl dnsmasq-base ffmpeg "$zip" samba >/dev/null

id pxekvm >/dev/null 2>&1 || useradd --system --home-dir /var/lib/pxekvm --shell /usr/sbin/nologin pxekvm
install -d -o pxekvm -g pxekvm -m 750 /var/lib/pxekvm
install -d -o pxekvm -g pxekvm -m 755 /var/lib/pxekvm/images
install -d -o root -g pxekvm -m 750 /etc/pxekvm

systemctl stop pxekvm-server 2>/dev/null || true
install -m 755 bin/pxekvm-server /usr/local/bin/pxekvm-server
rm -rf /usr/local/lib/pxekvm
cp -r lib /usr/local/lib/pxekvm
# Speichertest fürs Startmenü, ohne ihn fehlt dort nur dieser Eintrag
(t=$(mktemp -d); chmod 755 "$t"; cd "$t"; apt-get download -qq memtest86+ >/dev/null 2>&1 && dpkg-deb -x memtest86+*.deb . \
  && install -d /usr/local/lib/pxekvm/tools && for a in efi bin; do f=$(find boot -name "*x*64.$a" | head -1); [ -z "$f" ] || cp "$f" "/usr/local/lib/pxekvm/tools/memtest.$a"; done; rm -rf "$t") || true
chown -R root:root /usr/local/lib/pxekvm
chmod -R u=rwX,go=rX /usr/local/lib/pxekvm

if [ ! -f /etc/pxekvm/server.json ]; then
  smb=$(head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n')
  (umask 027; printf '{\n  "smbUser": "pxekvm",\n  "smbPassword": "%s"\n}\n' "$smb" > /etc/pxekvm/server.json)
  chgrp pxekvm /etc/pxekvm/server.json
  printf '%s\n%s\n' "$smb" "$smb" | smbpasswd -s -a pxekvm >/dev/null
fi

# Nur lesbare Freigabe für das Windows-Setup
cat > /etc/samba/pxekvm.conf <<'CONF'
[pxekvm]
  path = /var/lib/pxekvm/images
  read only = yes
  # sonst verweigert Samba den Start von setup.exe, weil den Dateien das x-Recht fehlt
  acl allow execute always = yes
  guest ok = no
  valid users = pxekvm
  browseable = no
CONF
grep -q '/etc/samba/pxekvm.conf' /etc/samba/smb.conf || printf '\ninclude = /etc/samba/pxekvm.conf\n' >> /etc/samba/smb.conf
testparm -s >/dev/null 2>&1 || { echo "Samba-Konfiguration fehlerhaft, bitte 'testparm' ausführen."; exit 1; }
systemctl enable -q smbd && systemctl restart smbd

install -m 644 pxekvm-server.service /etc/systemd/system/pxekvm-server.service
systemctl daemon-reload
systemctl enable -q --now pxekvm-server

for _ in $(seq 1 30); do
  curl -fsk https://127.0.0.1/healthz >/dev/null 2>&1 && break
  sleep 1
done
if ! curl -fsk https://127.0.0.1/healthz >/dev/null 2>&1; then
  echo "Der Server antwortet nicht:"; journalctl -u pxekvm-server -n 30 --no-pager; exit 1
fi
ip=$(hostname -I | awk '{print $1}')
echo
echo "PXE-KVM $(cat VERSION) läuft: https://$ip/"
if [ -s /var/lib/pxekvm/setup-code ]; then
  echo "Einrichtungscode: $(cat /var/lib/pxekvm/setup-code)"
fi
