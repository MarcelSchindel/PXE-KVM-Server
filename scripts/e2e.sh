#!/usr/bin/env bash
# Echter Durchlauf auf einem Testrechner mit KVM (nicht auf einem produktiven System):
# installiert das gebaute Paket, lädt eine Vorlage und installiert damit eine VM per PXE.
#   sudo bash scripts/e2e.sh almalinux-9 [bios|uefi|ohnesb] [de|en] [desktop|neben|allein|voll|wache|platz|echt|kde|hyprland]
# neben = Dual-Boot in den freien Platz, allein = dasselbe mit nur einer Festplatte, voll = Dual-Boot ohne freien Platz, muss ohne Änderung abbrechen
# wache = wie allein, erwartet aber einen Abbruch ohne Änderung (für absichtlich falsche Antwortdateien)
# platz = Windows bekommt 64 GB, der Rest der Platte bleibt frei
# echt = installiert erst Windows Server 2022 mit 64 GB, dann die Vorlage daneben, und startet zuletzt Windows über das Menü
# shellcheck disable=SC2054,SC2015
set -euo pipefail
KEY=$1 FW=${2:-bios} LANG_=${3:-de} ART=${4:-} DESK='' ENV='' KEEP=false GB=0 PLATTE=40G
case $ART in desktop) DESK=1 ;; kde|hyprland) DESK=1 ENV=$ART ;; neben|allein|voll|wache|echt) KEEP=true ;; platz) GB=64 PLATTE=90G ;; esac
PKG=$(realpath dist/pxekvm)
if [ "$ART" = echt ]; then
  BEHALTEN=/var/tmp/windows; rm -rf $BEHALTEN; mkdir -p $BEHALTEN
  BEHALTEN=$BEHALTEN bash "$0" server-2022 uefi de platz
  systemctl stop pxekvm-server; rm -rf /var/lib/pxekvm /etc/pxekvm
fi
W=/tmp/e2e; rm -rf $W; mkdir -p $W/shots; cd $W
PW='Test-Passwort-1'
log() { printf '%(%H:%M:%S)T  %s\n' -1 "$*"; }

(cd "$PKG" && bash install.sh)
printf 'ADMIN_NAME=test\nADMIN_PASSWORD=%s\nPXE=1\nIMAGES=\n' "$PW" | (cd / && sudo -u pxekvm /usr/local/bin/pxekvm-server -provision)
systemctl restart pxekvm-server
IP=$(ip -4 route get 1.1.1.1 | sed -n 's/.* src \([0-9.]*\).*/\1/p')
api() { curl -fsSk --retry 5 --retry-connrefused -b $W/ck -c $W/ck -X "$1" "https://$IP/api$2" ${3:+-H 'Content-Type: application/json' -d "$3"}; }
sleep 3
api POST /login "$(jq -n --arg p "$PW" '{name:"test",password:$p}')" >/dev/null

log "Vorlage $KEY wird geladen"
IMG=$(api POST /images/catalog "{\"key\":\"$KEY\",\"lang\":\"$LANG_\"}" | jq .id)
while :; do
  I=$(api GET /images | jq -c ".images[] | select(.id==$IMG)")
  case $(jq -r .status <<< "$I") in
    ready) break ;;
    error) log "Fehler: $(jq -r .error <<< "$I")"; exit 1 ;;
  esac
  sleep 5
done
log "Bereit: $(jq -c '{name,kind,size,spec}' <<< "$I")"
KIND=$(jq -r .kind <<< "$I")
ED=$(jq -r '[.spec.editions[]? | select(.core|not)][0].index // 1' <<< "$I")

MAC=52:54:00:12:34:56
ID=$(api POST /machines "{\"name\":\"pc1\",\"mac\":\"$MAC\",\"console\":\"none\"}" | jq .id)
ssh-keygen -q -t ed25519 -N '' -f $W/key
P=$(jq -n --arg k "$(cat $W/key.pub)" --argjson e "$ED" --argjson d "$([ -n "$DESK" ] && echo true || echo false)" --arg v "$ENV" --argjson b "$KEEP" --argjson g "$GB" \
  '{hostname:"pc1",username:"marcel",password:"Geheim-1234",sshKey:$k,disk:"",productKey:"",edition:$e,desktop:$d,env:$v,keep:$b,winGb:$g}')
api POST "/machines/$ID/install" "$(jq -n --argjson i "$IMG" --argjson p "$P" '{imageId:$i,start:false,confirm:"pc1",params:$p}')"

# Zweite Festplatte: Sie muss die Installation unverändert überstehen.
if [ "$ART" = echt ]; then
  mv /var/tmp/windows/disk.img disk.img
  L=$(losetup -Prf --show disk.img); udevadm settle; mkdir -p esp; ALT=$(sha256sum < "${L}p3"); losetup -d "$L"
  sfdisk -d disk.img | grep 'start=' | head -3 | sed 's/, name=.*//' > tabelle.alt
else qemu-img create -q -f raw disk.img $PLATTE; fi
if $KEEP && [ "$ART" != echt ]; then # Platte wie nach einer Windows-Installation: ESP mit Windows-Bootmanager, MSR, Datenpartition
  printf 'label: gpt\nsize=300M,type=C12A7328-F81F-11D2-BA4B-00A0C93EC93B\nsize=16M,type=E3C9E316-0B5C-4DB8-817D-F92DF00215AE\n%stype=EBD0A0A2-B9E5-4433-87C0-68B6B72699C7\n' "$([ "$ART" = voll ] || echo size=9G,)" | sfdisk -q disk.img
  L=$(losetup -Pf --show disk.img); udevadm settle
  mkfs.vfat -F32 "${L}p1" >/dev/null; mkdir -p esp; mount "${L}p1" esp
  mkdir -p esp/EFI/Microsoft/Boot; echo Bootmanager > esp/EFI/Microsoft/Boot/bootmgfw.efi; echo BCD > esp/EFI/Microsoft/Boot/BCD; umount esp
  mkfs.ntfs -Q "${L}p3" >/dev/null 2>&1 || true
  head -c 1M /dev/urandom | dd of="${L}p3" bs=1M seek=5000 conv=notrunc status=none
  sync; ALT=$(sha256sum < "${L}p3"); losetup -d "$L"
  sfdisk -d disk.img | grep 'start=' | head -3 | sed 's/, name=.*//' > tabelle.alt
  case $ART in voll|wache) ;; *) false ;; esac && GANZ=$(sha256sum < disk.img)
fi
head -c 64M /dev/zero | tr '\0' 'X' > zweite.img; SUM=$(sha256sum < zweite.img)
Q=(-enable-kvm -cpu host -smp 4 -m "${MEM:-6144}" -display none -vga std -monitor "unix:$W/mon,server,nowait" -serial "file:$W/serial.log" -device qemu-xhci -device usb-tablet)
NET="user,id=n,hostfwd=tcp:127.0.0.1:2222-:22"
if [ "$FW" = bios ]; then
  NET+=",tftp=/var/lib/pxekvm/tftp,bootfile=undionly.kpxe"
else
  CODE=OVMF_CODE_4M.secboot.fd; VARS=OVMF_VARS_4M.ms.fd
  [ "$FW" = uefi ] || VARS=OVMF_VARS_4M.fd # Secure Boot aus
  cp /usr/share/OVMF/$VARS vars.fd; [ "$ART" != echt ] || cp /var/tmp/windows/vars.fd vars.fd
  Q+=(-machine "q35,smm=on" -global driver=cfi.pflash01,property=secure,value=on
    -drive if=pflash,format=raw,readonly=on,file="/usr/share/OVMF/$CODE" -drive if=pflash,format=raw,file=vars.fd)
  NET+=",tftp=/var/lib/pxekvm/tftp,bootfile=snponly-shim.efi"
  mkdir tpm; [ "$ART" != echt ] || cp -r /var/tmp/windows/tpm/. tpm/; swtpm socket --tpm2 --tpmstate dir=tpm --ctrl type=unixio,path=tpm/sock --daemon
  Q+=(-chardev "socket,id=tpm,path=$W/tpm/sock" -tpmdev emulator,id=t,chardev=tpm -device tpm-crb,tpmdev=t)
fi
if [ "$KIND" = windows ] || [ "$ART" = echt ]; then
  I=,bootindex=2; [ "$ART" != echt ] || I= # sonst startet die Firmware am Bootmenü vorbei immer Windows
  Q+=(-drive file=disk.img,format=raw,if=none,id=d,discard=unmap -device "ide-hd,drive=d,bus=ide.0$I" -device "e1000e,netdev=n,mac=$MAC,bootindex=1")
else
  Q+=(-device virtio-scsi-pci -drive file=disk.img,format=raw,if=none,id=d,discard=unmap -device scsi-hd,drive=d,bootindex=2
    -device "virtio-net-pci,netdev=n,mac=$MAC,bootindex=1")
  # Mit nur einer Platte verhalten sich manche Installer anders.
  case $ART in allein|voll|wache) ;; *) Q+=(-drive file=zweite.img,if=none,id=z,format=raw -device scsi-hd,drive=z) ;; esac
fi
X=(); [ "$ART" != echt ] || X=(-no-reboot) # nach der Installation startet die VM unten neu, mit der Reihenfolge der Firmware
qemu-system-x86_64 "${Q[@]}" -netdev "$NET" "${X[@]}" &
VM=$!
lesen() { echo "--- $1"; convert "$1" -colorspace Gray -resize 250% -negate png:- | tesseract - - --psm 6 2>/dev/null | grep -v '^ *$' | head -50 || true; }
ende() {
  local rc=$?
  if [ $rc -ne 0 ]; then # Bildschirm als Text ins Protokoll
    shot ende
    if [ "$KIND" = cachyos ] && [ "$S" = "done" ]; then # Protokoll des installierten Systems von der Platte lesen
      kill $VM; wait $VM 2>/dev/null || true
      L=$(losetup -Pf --show disk.img); udevadm settle; mkdir -p r; lsblk -f "$L"
      mount -o ro,rescue=nologreplay,subvol=@ "${L}p2" r || mount -o ro,subvol=@ "${L}p2" r || true
      mount -o ro,subvol=@log "${L}p2" r/var/log || true
      grep -v '^#' r/etc/fstab; ls r/usr/share/wayland-sessions r/etc/systemd/system/multi-user.target.wants r/etc/systemd/system/display-manager.service; grep -n 'tuple' r/etc/ufw/user.rules
      journalctl --no-pager -D r/var/log/journal -p warning | tail -40; echo ...; journalctl --no-pager -D r/var/log/journal | grep -iE 'ufw|sshd|dhcp|NetworkManager|display|plasma|sddm|Reached target|Failed' | tail -70
      umount -R r; losetup -d "$L"
    elif [ "$KIND" = cachyos ]; then # auf Konsole 3 nachsehen, das Live-System hat kein root-Kennwort
      taste() { echo "sendkey $1" | socat - "unix-connect:$W/mon" >/dev/null 2>&1; sleep 0.15; }
      tippe() { local i c; for ((i = 0; i < ${#1}; i++)); do c=${1:i:1}; case $c in ' ') c='spc' ;; -) c='minus' ;; /) c='slash' ;; .) c='dot' ;; ';') c='semicolon' ;; esac; taste "$c"; done; taste ret; sleep 4; }
      taste ctrl-alt-f3; sleep 3; tippe root; tippe 'clear;systemctl --no-pager status pxekvm;ip a;ip r;systemctl --failed'; shot zz1
      tippe 'clear;journalctl --no-pager -b -u NetworkManager -u dhcpcd -n 40'; shot zz3
      tippe 'clear;tail -n 40 /run/pxekvm.log'; shot zz2
    fi
    n=4; [ "$KIND" != windows ] || n=12
    for f in $(find shots -name '*.png' | sort | tail -$n); do
      cmp -s "$f" vorher.png && continue; cp "$f" vorher.png # gleiche Bilder nur einmal
      lesen "$f"
    done
    echo '--- serielle Konsole'; tail -c 1500 serial.log
    echo '--- Server'; journalctl -u pxekvm-server --no-pager | tail -30
    echo '--- SSH'; timeout 15 ssh -v -i key -p 2222 -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o BatchMode=yes marcel@127.0.0.1 id 2>&1 | tail -12 || true
  fi
  kill $VM 2>/dev/null || true
}
trap ende EXIT
shot() { echo "screendump $W/shots/$1.ppm" | socat - "unix-connect:$W/mon" >/dev/null 2>&1 && sleep 1 && convert "$W/shots/$1.ppm" "$W/shots/$1.png" 2>/dev/null && rm -f "$W/shots/$1.ppm" || true; }

n=0 START=$SECONDS END=$((SECONDS + ${MAXMIN:-60} * 60))
while :; do
  J=$(api GET /machines | jq -c "(.machines? // .)[] | select(.id==$ID) | .job")
  S=$(jq -r .status <<< "$J")
  [ "$S" = "${LAST:-}" ] || { log "Auftrag: $S"; LAST=$S; }
  if [ "$KIND" = live ] && [ "$S" = installing ] && [ -z "${LIVE:-}" ]; then LIVE=1; END=$((SECONDS + 300)); fi
  if [ "$KIND" = cachyos ] && [ "$S" = booting ] && [ $SECONDS -gt $((START + 540)) ]; then log "Der Installer startet nicht"; exit 1; fi
  [ $((n++ % 4)) -ne 0 ] || shot "$(printf '%04d' "$n")"
  if [ "$ART" = platz ] && [ -z "${BEHALTEN:-}" ] && grep -q 'Neustart während' <<< "$J"; then # Aufteilung steht fest, der Rest dauert nur
    sfdisk -l disk.img; sfdisk -F disk.img; G=$(sfdisk -J disk.img | jq '.partitiontable.partitions[2].size / 2097152')
    log "Windows-Partition: $G GB"; [ "$G" = 64 ] && exit 0; exit 1
  fi
  B=$(find shots -name '*.png' | sort | tail -1)
  if [ "$KIND" = windows ] && [ -n "$B" ] && lesen "$B" | grep -q 'Setup wurde beendet'; then lesen "$B"; log "Das Windows-Setup ist gescheitert"; exit 1; fi
  case $S in
    done) break ;;
    failed|cancelled)
      if [ -n "${GANZ:-}" ] && grep -q 'nichts verändert' <<< "$J"; then
        jq -r '.events[].text' <<< "$J"; sleep 60; kill $VM; wait $VM 2>/dev/null || true
        [ "$(sha256sum < disk.img)" = "$GANZ" ] || { log "Die Platte wurde trotzdem verändert"; exit 1; }
        log "Abbruch wie erwartet, Platte unverändert"; exit 0
      fi
      jq . <<< "$J"; exit 1 ;;
  esac
  kill -0 $VM 2>/dev/null || { log "Die VM ist beendet"; exit 1; }
  if [ $SECONDS -gt $END ]; then
    [ -z "${LIVE:-}" ] || { log "Live-System nach 5 Minuten:"; shot live; lesen shots/live.png; identify -format '%wx%h, %k Farben\n' shots/live.png; exit 0; }
    log "Zeit abgelaufen"; jq . <<< "$J"; exit 1
  fi
  sleep 15
done
jq -r '.events[].text' <<< "$J"
[ "$KIND" != windows ] || { sleep 60; shot zuletzt; sfdisk -l disk.img; sfdisk -F disk.img; log "Windows ist installiert und angemeldet"
  if [ -n "${BEHALTEN:-}" ]; then
    echo system_powerdown | socat - "unix-connect:$W/mon" >/dev/null; for _ in $(seq 40); do kill -0 $VM 2>/dev/null || break; sleep 5; done
    kill -0 $VM 2>/dev/null && { shot aus; lesen shots/aus.png; log "Windows fährt nicht herunter, wird ausgeschaltet"; kill $VM; }
    wait $VM 2>/dev/null || true; sleep 2; mv disk.img "$BEHALTEN/"; cp vars.fd "$BEHALTEN/"; cp -r tpm "$BEHALTEN/"; pkill swtpm || true
  fi
  exit 0; }

if [ "$ART" = echt ]; then
  for _ in $(seq 40); do kill -0 $VM 2>/dev/null || break; sleep 3; done
  kill $VM 2>/dev/null || true; wait $VM 2>/dev/null || true; pkill swtpm || true; sleep 1
  swtpm socket --tpm2 --tpmstate dir=tpm --ctrl type=unixio,path=tpm/sock --daemon
  qemu-system-x86_64 "${Q[@]/,bootindex=1/}" -netdev "$NET" &
  VM=$!
fi
log "Warte auf den Start von der Festplatte"
for i in $(seq 1 36); do
  if OUT=$(ssh -i key -p 2222 -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o ConnectTimeout=5 -o BatchMode=yes -o LogLevel=ERROR marcel@127.0.0.1 \
    'hostname; . /etc/os-release; echo "$PRETTY_NAME"; echo Geheim-1234 | sudo -S -p "" id -un; systemctl get-default; findmnt -no SOURCE /; ls /usr/share/wayland-sessions 2>/dev/null; echo Geheim-1234 | sudo -S -p "" sh -c "grep -hi windows /boot/grub/grub.cfg /boot/grub2/grub.cfg" 2>/dev/null; systemctl is-active display-manager; true'); then break; fi
  [ "$i" -lt 36 ] || { shot zuletzt; log "Das installierte System ist nicht per SSH erreichbar"; exit 1; }
  sleep 10
done
shot zuletzt
echo "$OUT"
grep -qx pc1 <<< "$OUT" && grep -qx root <<< "$OUT" || { log "Hostname oder sudo stimmt nicht"; exit 1; }
[ -z "$DESK" ] || grep -qx graphical.target <<< "$OUT"
if [ "$ART" = echt ]; then # Windows über das Startmenü von Linux starten
  ssh -i key -p 2222 -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR marcel@127.0.0.1 'cat > w.sh; echo Geheim-1234 | sudo -S -p "" sh w.sh' <<'SH' || true
G=grub; C=/boot/grub/grub.cfg; [ -e $C ] || { G=grub2; C=/boot/grub2/grub.cfg; }
if [ $G = grub ]; then sed -i 's/^GRUB_DEFAULT=.*/GRUB_DEFAULT=saved/' /etc/default/grub; update-grub; fi
T=$(grep -o "menuentry 'Windows[^']*'" $C | head -1 | cut -d"'" -f2); echo "Menüeintrag: $T"
$G-reboot "$T"; sync; systemctl reboot
SH
  W_OK=''; for i in $(seq 14); do sleep 20; shot "win$i"; lesen "shots/win$i.png" > text; grep -E "[a-zA-Z]{5}" text | head -4 || true; ! grep -qiE 'Strg|Entf|Server-Manager|Anmeld|Papierkorb|Dashboard' text || { W_OK=1; break; }; done
  bild() { shot "$1"; echo "BILD $1 $(convert "shots/$1.png" -resize 480x -quality 45 jpg:- | base64 -w0)"; }
  if [ -z "$W_OK" ]; then bild w1; echo 'sendkey ctrl-alt-delete' | socat - "unix-connect:$W/mon" >/dev/null; sleep 8; bild w2; fi
  [ -n "$W_OK" ] || { log "Windows startet nicht über das Menü"; exit 1; }
  log "Windows startet über das Menü von Linux"
fi
kill $VM; wait $VM 2>/dev/null || true
[ "$(sha256sum < zweite.img)" = "$SUM" ] || { log "Die zweite Festplatte wurde verändert"; exit 1; }
if $KEEP; then
  grep -qi windows <<< "$OUT" || { log "Windows fehlt im Startmenü"; exit 1; }
  sfdisk -d disk.img; sfdisk -d disk.img | grep 'start=' | head -3 | sed 's/, name=.*//' | diff tabelle.alt - || { log "Alte Partitionen wurden verändert"; exit 1; }
  L=$(losetup -Prf --show disk.img); udevadm settle; mount -o ro "${L}p1" esp
  [ "$ART" = echt ] || [ "$(sha256sum < "${L}p3")" = "$ALT" ] || { log "Die Datenpartition wurde verändert"; exit 1; }
  [ -s esp/EFI/Microsoft/Boot/BCD ] && [ -s esp/EFI/Microsoft/Boot/bootmgfw.efi ] || { log "Der Windows-Bootmanager fehlt"; exit 1; }
  umount esp; losetup -d "$L"
fi
[ -z "$ENV" ] || grep -qi "${ENV/kde/plasma}" <<< "$OUT" || { log "Oberfläche $ENV fehlt"; exit 1; }
log "Alles in Ordnung"
