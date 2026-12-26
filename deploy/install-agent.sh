#!/usr/bin/env bash
# Richtet eine KVM-Box ein. Den fertigen Aufruf zeigt die Weboberfläche beim Anlegen eines Rechners.
#   --board pi4|rk3588|usb   Hardware, sonst automatisch erkannt
#   --source /dev/videoN     Videoeingang, sonst automatisch
#   --gpio CHIP:POWER:RESET[:LED]   Power-Steuerung, z. B. gpiochip0:23:27:24
set -euo pipefail
SERVER='' TOKEN='' FP='' BOARD='' SOURCE='' GPIO=''
while [ $# -gt 0 ]; do
  [ $# -ge 2 ] || { echo "Für $1 fehlt der Wert."; exit 1; }
  case $1 in
    --server) SERVER=$2 ;; --token) TOKEN=$2 ;; --fingerprint) FP=$2 ;; --board) BOARD=$2 ;; --source) SOURCE=$2 ;; --gpio) GPIO=$2 ;;
    *) echo "Unbekannte Option: $1"; exit 1 ;;
  esac
  shift 2
done
[ "$(id -u)" = 0 ] || { echo "Bitte mit sudo ausführen."; exit 1; }
[[ $SERVER =~ ^https://[A-Za-z0-9.:-]+$ && $TOKEN =~ ^[0-9a-f]{64}$ && $FP =~ ^([0-9a-f]{64})?$ ]] || { echo "--server, --token oder --fingerprint ungültig."; exit 1; }
arch=$(dpkg --print-architecture)
case $arch in amd64|arm64) ;; *) echo "Nur 64-Bit-Systeme (amd64, arm64) werden unterstützt."; exit 1 ;; esac

model=$(tr -d '\0' < /proc/device-tree/model 2>/dev/null || true)
compat=$(tr '\0' ' ' < /proc/device-tree/compatible 2>/dev/null || true)
if [ -z "$BOARD" ]; then
  case "$model $compat" in *"Raspberry Pi 4"*|*"Raspberry Pi Zero 2"*) BOARD=pi4 ;; *rk3588*) BOARD=rk3588 ;; *) BOARD=usb ;; esac
fi
echo "Hardware: ${model:-unbekannt}, Profil $BOARD"

export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y -qq --no-install-recommends ffmpeg v4l-utils curl ca-certificates >/dev/null
reboot=''
enc=x264 edid=1080p60 bitrate=12000
case $BOARD in
  pi4)
    enc=v4l2m2m edid=1080p50
    cfg=/boot/firmware/config.txt; [ -f $cfg ] || cfg=/boot/config.txt
    for l in 'dtoverlay=tc358743' 'dtoverlay=dwc2,dr_mode=peripheral'; do
      grep -qxF "$l" "$cfg" || { printf '\n[all]\n%s\n' "$l" >> "$cfg"; reboot=1; }
    done ;;
  rk3588)
    enc=rockchip bitrate=20000
    apt-get install -y -qq --no-install-recommends gstreamer1.0-tools gstreamer1.0-plugins-base gstreamer1.0-plugins-good gstreamer1.0-plugins-bad >/dev/null
    gst-inspect-1.0 mpph264enc >/dev/null 2>&1 || echo "Hinweis: Das GStreamer-Modul für den Rockchip-Encoder (mpph264enc) fehlt. Es gehört zum System-Image des Board-Herstellers." ;;
  usb) edid=none ;;
  *) echo "Unbekanntes Profil $BOARD"; exit 1 ;;
esac
if [ -z "$SOURCE" ]; then
  SOURCE=$(v4l2-ctl --list-devices 2>/dev/null | awk 'tolower($0) ~ /hdmirx|hdmi_receiver|unicam|tc358743|usb/ {f=1; next} /^[^ \t]/ {f=0} f && /\/dev\/video/ {print $1; exit}')
  SOURCE=${SOURCE:-/dev/video0}
fi
[[ $SOURCE =~ ^/dev/[A-Za-z0-9/_.-]+$ ]] || { echo "Ungültiger Videoeingang."; exit 1; }
gpio=''
if [ -n "$GPIO" ]; then
  [[ $GPIO =~ ^[a-z0-9]+:[0-9]+:[0-9]+(:[0-9]+)?$ ]] || { echo "--gpio bitte so angeben: gpiochip0:23:27:24"; exit 1; }
  IFS=: read -r chip p r l <<< "$GPIO"
  gpio=$(printf ',\n  "gpioChip": "%s",\n  "gpio": {"power": %d, "reset": %d, "led": %d}' "$chip" "$p" "$r" "${l:--1}")
fi

tls=(); [ -n "$FP" ] && tls=(-k)
tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT
if [ -n "$FP" ]; then
  host=${SERVER#https://}; [[ $host == *:* ]] || host=$host:443
  got=$(openssl s_client -connect "$host" </dev/null 2>/dev/null | openssl x509 -outform DER | sha256sum | cut -d' ' -f1)
  [ "$got" = "$FP" ] || { echo "Das Serverzertifikat passt nicht zum Fingerabdruck."; exit 1; }
  pin=$(openssl s_client -connect "$host" </dev/null 2>/dev/null | openssl x509 -pubkey -noout | openssl pkey -pubin -outform DER | openssl dgst -sha256 -binary | base64)
  tls+=(--pinnedpubkey "sha256//$pin")
fi
curl -fsSL "${tls[@]}" -o "$tmp" "$SERVER/agent/bin/$arch"
systemctl stop pxekvm-agent 2>/dev/null || true
install -m 755 "$tmp" /usr/local/bin/pxekvm-agent
install -d -m 700 /etc/pxekvm
(umask 077; cat > /etc/pxekvm/agent.json <<JSON
{
  "server": "$SERVER",
  "token": "$TOKEN",
  "fingerprint": "$FP",
  "source": "$SOURCE",
  "encoder": "$enc",
  "bitrate": $bitrate,
  "edid": "$edid"$gpio
}
JSON
)
echo libcomposite > /etc/modules-load.d/pxekvm.conf
cat > /etc/systemd/system/pxekvm-agent.service <<'UNIT'
[Unit]
Description=PXE-KVM Box
After=network-online.target sys-kernel-config.mount
Wants=network-online.target sys-kernel-config.mount

[Service]
ExecStartPre=-/sbin/modprobe libcomposite
ExecStart=/usr/local/bin/pxekvm-agent
Restart=always
RestartSec=3
Nice=-10
StateDirectory=pxekvm-agent
ProtectHome=yes
PrivateTmp=yes

[Install]
WantedBy=multi-user.target
UNIT
systemctl daemon-reload
systemctl enable -q --now pxekvm-agent
echo "KVM-Box eingerichtet, Videoeingang $SOURCE, Encoder $enc."
[ -z "$reboot" ] || echo "Bitte jetzt einmal neu starten, damit HDMI-Eingang und USB-Anschluss aktiv werden: sudo reboot"
