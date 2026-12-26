#!/usr/bin/env bash
# PXE-KVM: komplette Einrichtung auf einem Proxmox-Host.
#
#   bash pxekvm-setup.sh                 fragt das Nötige ab, Enter übernimmt den Vorschlag
#   bash pxekvm-setup.sh --yes           ohne Fragen, alles mit Vorschlägen
#   bash pxekvm-setup.sh --update 120    vorhandene PXE-KVM-VM aktualisieren
#
# Optionen: --id 120  --name pxekvm  --storage local-lvm  --bridge vmbr0  --vlan 10
#   --ip 10.10.1.50/24|dhcp  --gw 10.10.1.1  --dns 10.10.1.1  --cores 2  --memory 2048  --disk 64
#   --admin marcel  --no-pxe  --no-proxmox  --no-images
#   Das Passwort lässt sich mit der Umgebungsvariablen PXEKVM_PASSWORD vorgeben.
set -Eeuo pipefail
trap 'printf "\nFehler in Zeile %s: %s\n" "$LINENO" "$BASH_COMMAND" >&2' ERR
# In Pipes liest der letzte Befehl immer alles (kein head, grep -q, awk exit): Sonst bricht
# der Schreiber mit SIGPIPE ab, und pipefail beendet das Skript.

ID='' NAME=pxekvm STORAGE='' BRIDGE='' VLAN='' IP='' GW='' DNS='' CORES=2 MEM=2048 DISK=64
ADMIN='' PASSWORD=${PXEKVM_PASSWORD:-} PXE=1 PVE=1 IMAGES=debian-13 YES='' UPDATE='' GENERATED=''
WORK='' CREATED='' TOKEN='' SSH=() PKG=''

say() { printf '\n\033[1m%s\033[0m\n' "$*"; }
die() { printf '\nFehler: %s\n' "$*" >&2; exit 1; }

ask() { # ask VARIABLE "Frage" "Vorschlag"
  local -n ref=$1
  [ -z "$ref" ] || return 0
  ref=$3
  [ -z "$YES" ] || return 0
  local a
  read -r -p "$2 [${3:-keine}]: " a </dev/tty || true
  [ -z "$a" ] || ref=$a
}

# shellcheck disable=SC2317  # läuft über trap
cleanup() {
  local code=$?
  [ -z "$WORK" ] || rm -rf "$WORK"
  if [ "$code" -ne 0 ] && [ -n "$CREATED" ]; then
    printf '\nDie Einrichtung wurde nicht fertig. So entfernst du die Reste wieder:\n  qm stop %s; qm destroy %s\n' "$ID" "$ID" >&2
    [ -z "$TOKEN" ] || printf '  pveum user token remove pxekvm@pve %s\n' "$TOKEN" >&2
  fi
}
trap cleanup EXIT

parse() {
  while [ $# -gt 0 ]; do
    case $1 in
      --yes|-y) YES=1; shift; continue ;;
      --no-pxe) PXE=0; shift; continue ;;
      --no-proxmox) PVE=0; shift; continue ;;
      --no-images) IMAGES=''; shift; continue ;;
      --help|-h) sed -n '2,/^set -/{/^#/p}' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    esac
    [ $# -ge 2 ] || die "Für $1 fehlt der Wert."
    case $1 in
      --id) ID=$2 ;; --name) NAME=$2 ;; --storage) STORAGE=$2 ;; --bridge) BRIDGE=$2 ;; --vlan) VLAN=$2 ;;
      --ip) IP=$2 ;; --gw) GW=$2 ;; --dns) DNS=$2 ;; --cores) CORES=$2 ;; --memory) MEM=$2 ;; --disk) DISK=$2 ;;
      --admin) ADMIN=$2 ;; --update) UPDATE=$2 ;;
      *) die "Unbekannte Option: $1 (Hilfe mit --help)" ;;
    esac
    shift 2
  done
}

checks() {
  [ "$(id -u)" = 0 ] || die "Bitte als root ausführen."
  local c
  for c in qm pvesm pvesh pveum; do
    command -v "$c" >/dev/null || die "Dieses Skript läuft direkt auf dem Proxmox-Host ($c fehlt)."
  done
  [ "$(dpkg --print-architecture)" = amd64 ] || die "Nur Proxmox auf x86-64 wird unterstützt."
  if [ -z "$YES" ] && [ -z "$UPDATE" ] && ! { : </dev/tty; } 2>/dev/null; then
    die "Keine Eingabe möglich. Mit --yes laufen lassen."
  fi
}

unpack() { # Das Paket hängt hinter der letzten Zeile dieses Skripts.
  local line
  line=$(grep -an -m1 '^__PAKET__$' "$0" | cut -d: -f1) || true
  [ -n "$line" ] || die "In dieser Datei fehlt das Paket. Bitte pxekvm-setup-….sh aus dem Release verwenden."
  mkdir "$WORK/pkg"
  tail -n "+$((line + 1))" "$0" | tar -xz -C "$WORK/pkg" 2>/dev/null || die "Die Datei ist beschädigt, bitte neu kopieren."
  PKG=$WORK/pkg/pxekvm
  [ -x "$PKG/bin/pxekvm-server" ] || die "Das Paket ist unvollständig."
}

is_ip4() { [[ $1 =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]]; }

questions() {
  local stores def gw
  stores=$(pvesm status --content images | awk 'NR>1 && $3=="active" {print $1}')
  [ -n "$stores" ] || die "Kein aktiver Speicher für VM-Festplatten gefunden."
  def=$(grep -x local-lvm <<< "$stores" || pvesm status --content images | awk 'NR>1 && $3=="active"' | sort -k6 -n | awk 'END {print $1}')
  gw=$(ip -4 route show default | awk '!n++ {print $3}')
  local br
  br=$(ip -4 route show default | awk '{for (i=1;i<NF;i++) if ($i=="dev" && !n++) print $(i+1)}')
  br=${br%%.*}; [[ $br == vmbr* ]] || br=vmbr0

  [ -n "$YES" ] || say "PXE-KVM einrichten (Enter übernimmt den Vorschlag)"
  ask ID "VM-ID" "$(pvesh get /cluster/nextid | tr -dc 0-9)"
  ask STORAGE "Speicher ($(tr '\n' ' ' <<< "$stores"| sed 's/ $//'))" "$def"
  ask BRIDGE "Netzwerk-Bridge" "$br"
  if [ -z "$YES" ] && [ -z "$VLAN" ]; then ask VLAN "VLAN-Nummer, leer = keine" ""; fi
  ask IP "IP-Adresse, z. B. ${gw%.*}.50/24, oder dhcp" dhcp
  if [ "$IP" != dhcp ]; then
    ask GW "Gateway" "$gw"
    ask DNS "DNS-Server" "$GW"
  fi
  ask ADMIN "Benutzername für die Weboberfläche" admin
  if [ -z "$PASSWORD" ] && [ -z "$YES" ]; then
    local again
    while :; do
      read -r -s -p "Passwort, mindestens 10 Zeichen, leer = erzeugen: " PASSWORD </dev/tty; echo
      [ -n "$PASSWORD" ] || break
      [ ${#PASSWORD} -ge 10 ] || { echo "Zu kurz."; continue; }
      read -r -s -p "Passwort wiederholen: " again </dev/tty; echo
      [ "$PASSWORD" = "$again" ] && break
      echo "Die Passwörter sind nicht gleich."
    done
  fi
  if [ -z "$PASSWORD" ]; then
    PASSWORD=$(head -c 200 /dev/urandom | base64 | tr -dc 'a-km-zA-HJ-NP-Z2-9' | cut -c1-18)
    GENERATED=1
  fi

  [[ $ID =~ ^[0-9]{3,9}$ ]] || die "VM-ID ungültig: $ID"
  if qm status "$ID" >/dev/null 2>&1 || pct status "$ID" >/dev/null 2>&1; then die "Die ID $ID ist schon vergeben."; fi
  grep -qx -- "$STORAGE" <<< "$stores" || die "Speicher $STORAGE ist nicht geeignet. Möglich: $(tr '\n' ' ' <<< "$stores")"
  [ -d "/sys/class/net/$BRIDGE" ] || die "Die Bridge $BRIDGE gibt es nicht."
  [[ $NAME =~ ^[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?$ ]] || die "Name ungültig: $NAME"
  [[ -z $VLAN || $VLAN =~ ^[0-9]{1,4}$ ]] || die "VLAN ungültig: $VLAN"
  [[ $CORES =~ ^[0-9]+$ && $MEM =~ ^[0-9]+$ && $DISK =~ ^[0-9]+$ ]] || die "Kerne, RAM und Festplatte bitte als Zahl angeben."
  [ "$DISK" -ge 10 ] || die "Die Festplatte braucht mindestens 10 GB."
  [[ $ADMIN =~ ^[A-Za-z0-9._-]{2,40}$ ]] || die "Benutzername ungültig: $ADMIN"
  [ ${#PASSWORD} -ge 10 ] || die "Das Passwort braucht mindestens 10 Zeichen."
  if [ "$IP" != dhcp ]; then
    [[ $IP == */* ]] || IP=$IP/24
    { is_ip4 "${IP%/*}" && [[ ${IP#*/} =~ ^[0-9]{1,2}$ ]]; } || die "IP-Adresse ungültig: $IP"
    is_ip4 "$GW" || die "Gateway ungültig: ${GW:-fehlt}"
    is_ip4 "$DNS" || die "DNS-Server ungültig: $DNS"
    if ping -c1 -W1 "${IP%/*}" >/dev/null 2>&1; then die "Die Adresse ${IP%/*} wird schon benutzt."; fi
  fi

  say "Das wird angelegt"
  cat <<TXT
  VM           $ID ($NAME), $CORES Kerne, $MEM MB RAM, $DISK GB auf $STORAGE
  Netzwerk     $BRIDGE${VLAN:+, VLAN $VLAN}, $IP
  Konto        $ADMIN
  PXE-Server   $([ $PXE = 1 ] && echo "ein, installiert nur Rechner mit bestätigtem Auftrag" || echo aus)
  Proxmox      $([ $PVE = 1 ] && echo "eigener Benutzer pxekvm@pve, darf alle VMs ansehen, starten, stoppen und bedienen" || echo "keine Anbindung")
  Vorlagen     ${IMAGES:-keine}
TXT
  if [ -z "$YES" ]; then
    local ok
    read -r -p "Los geht's? [J/n]: " ok </dev/tty
    [[ ${ok:-j} =~ ^[JjYy] ]] || { echo "Nichts verändert."; exit 0; }
  fi
}

ssh_setup() {
  ssh-keygen -q -t ed25519 -N '' -C pxekvm-setup -f "$WORK/key"
  SSH=(-i "$WORK/key" -o StrictHostKeyChecking=accept-new -o "UserKnownHostsFile=$WORK/known" -o ConnectTimeout=5 -o BatchMode=yes -o IdentitiesOnly=yes -o LogLevel=ERROR)
}
# shellcheck disable=SC2029  # Befehle sollen hier zusammengesetzt werden
vm() { ssh "${SSH[@]}" "admin@$ADDR" "$@"; }

create_vm() {
  local img=debian-13-genericcloud-amd64.qcow2 base=https://cloud.debian.org/images/cloud/trixie/latest
  say "1/4  Debian 13 wird geladen"
  curl -fL --retry 3 --progress-bar -o "$WORK/$img" "$base/$img" || die "Der Download von cloud.debian.org ist fehlgeschlagen."
  curl -fsSL --retry 3 "$base/SHA512SUMS" | grep " $img\$" > "$WORK/sums" || die "Prüfsummen nicht abrufbar."
  (cd "$WORK" && sha512sum --quiet -c sums) || die "Die Prüfsumme des Debian-Images stimmt nicht."

  say "2/4  VM wird angelegt"
  cat "$WORK/key.pub" > "$WORK/keys"
  if [ -s /root/.ssh/authorized_keys ]; then grep -E '^(ssh-|ecdsa-|sk-)' /root/.ssh/authorized_keys >> "$WORK/keys" || true; fi
  qm create "$ID" --name "$NAME" --ostype l26 --cores "$CORES" --memory "$MEM" --cpu host \
    --net0 "virtio,bridge=$BRIDGE${VLAN:+,tag=$VLAN}" --scsihw virtio-scsi-single --agent enabled=1 --onboot 1 \
    --serial0 socket --vga std --description "PXE-KVM Server" >/dev/null
  CREATED=1
  qm set "$ID" --scsi0 "$STORAGE:0,import-from=$WORK/$img,discard=on,iothread=1" >/dev/null
  qm resize "$ID" scsi0 "${DISK}G" >/dev/null
  local net="ip=$IP"
  [ "$IP" = dhcp ] || net+=",gw=$GW"
  qm set "$ID" --ide2 "$STORAGE:cloudinit" --boot order=scsi0 --ciuser admin --sshkeys "$WORK/keys" --ipconfig0 "$net" >/dev/null
  [ -z "$DNS" ] || qm set "$ID" --nameserver "$DNS" >/dev/null
  qm start "$ID" >/dev/null

  ADDR=${IP%/*}
  [ "$IP" != dhcp ] || find_addr
  echo "Warte, bis die VM unter $ADDR erreichbar ist ..."
  local i
  for i in $(seq 1 80); do
    vm true 2>/dev/null && break
    [ "$i" -lt 80 ] || die "Die VM antwortet nicht per SSH auf $ADDR. Stimmen IP, Gateway und VLAN, und kommt der Host in dieses Netz?"
    sleep 3
  done
  vm 'cloud-init status --wait >/dev/null 2>&1 || true'
}

find_addr() {
  local mac own i h
  mac=$(qm config "$ID" | sed -n 's/^net0:.*virtio=\([0-9A-Fa-f:]*\).*/\1/p')
  mac=${mac,,}
  echo "Warte auf die DHCP-Adresse (MAC $mac) ..."
  own=$(ip -4 -o addr show dev "$BRIDGE" | awk '!n++ {print $4}')
  ADDR=''
  for i in $(seq 1 40); do
    if [ -n "$own" ]; then # Nachbarn ansprechen, damit die VM in der ARP-Tabelle steht
      for h in $(seq 1 254); do ping -c1 -W1 "${own%.*}.$h" >/dev/null 2>&1 & done
      wait
    fi
    ADDR=$(ip -4 neigh | awk -v m="$mac" 'tolower($5)==m && !n++ {print $1}')
    [ -z "$ADDR" ] || return 0
    [ -n "$own" ] || break
    sleep 2
  done
  [ -z "$YES" ] || die "Die DHCP-Adresse ließ sich nicht ermitteln. Bitte mit --ip eine feste Adresse vorgeben."
  read -r -p "Adresse nicht gefunden. Bitte im Router nachsehen (MAC $mac) und eingeben: " ADDR </dev/tty
  is_ip4 "$ADDR" || die "Ungültige Adresse."
}

install_tool() {
  say "3/4  PXE-KVM wird installiert"
  tar -C "$PKG" -cz . | vm 'rm -rf pxekvm && mkdir pxekvm && tar -xz -C pxekvm'
  vm 'export DEBIAN_FRONTEND=noninteractive; sudo -E apt-get update -qq && sudo -E apt-get install -y -qq qemu-guest-agent >/dev/null; sudo systemctl start qemu-guest-agent || true'
  vm 'cd pxekvm && sudo bash install.sh && cd && rm -rf pxekvm' > "$WORK/install.log" 2>&1 || { tail -30 "$WORK/install.log"; die "Die Installation in der VM ist fehlgeschlagen."; }
  echo "Installiert."
}

pve_access() { # eigener Benutzer mit wenigen Rechten, Zugang gilt nur für diese VM
  local privs="VM.Audit VM.Console VM.PowerMgmt VM.Config.Options" host fp json
  if pveum role list --output-format json | grep '"roleid" *: *"PXEKVM"' >/dev/null; then
    pveum role modify PXEKVM --privs "$privs"
  else
    pveum role add PXEKVM --privs "$privs"
  fi
  pveum user list --output-format json | grep '"userid" *: *"pxekvm@pve"' >/dev/null || pveum user add pxekvm@pve --comment "PXE-KVM Server"
  pveum acl modify /vms --users pxekvm@pve --roles PXEKVM
  TOKEN=vm$ID
  pveum user token remove pxekvm@pve "$TOKEN" >/dev/null 2>&1 || true
  json=$(pveum user token add pxekvm@pve "$TOKEN" --privsep 0 --output-format json)
  PVE_SECRET=$(sed -n 's/.*"value" *: *"\([0-9a-f-]*\)".*/\1/p' <<< "$json")
  [ -n "$PVE_SECRET" ] || die "Proxmox hat kein Token geliefert."
  # Die Adresse des Hosts, über die er die VM erreicht, ist auch von dort erreichbar.
  host=$(ip -4 route get "$ADDR" | sed -n 's/.* src \([0-9.]*\).*/\1/p' | awk 'NR==1')
  fp=$(openssl s_client -connect 127.0.0.1:8006 </dev/null 2>/dev/null | openssl x509 -outform DER | sha256sum | cut -d' ' -f1)
  printf 'PVE_URL=https://%s:8006\nPVE_TOKEN_ID=pxekvm@pve!%s\nPVE_SECRET=%s\nPVE_FINGERPRINT=%s\n' "$host" "$TOKEN" "$PVE_SECRET" "$fp"
}

configure() {
  say "4/4  PXE-KVM wird konfiguriert"
  (
    umask 077
    printf 'ADMIN_NAME=%s\nADMIN_PASSWORD=%s\nPXE=%s\nIMAGES=%s\n' "$ADMIN" "$PASSWORD" "$PXE" "$IMAGES" > "$WORK/conf"
  )
  if [ "$PVE" = 1 ]; then
    TOKEN=vm$ID
    pve_access > "$WORK/pve" || die "Der Proxmox-Zugang ließ sich nicht anlegen."
    cat "$WORK/pve" >> "$WORK/conf"
  fi
  vm 'cd / && sudo -u pxekvm /usr/local/bin/pxekvm-server -provision' < "$WORK/conf" \
    || echo "Hinweis: Bitte die Proxmox-Verbindung später unter Einstellungen prüfen."
  vm 'sudo systemctl restart pxekvm-server'
  local i
  for i in $(seq 1 20); do
    curl -fsk "https://$ADDR/api/state" 2>/dev/null | grep '"setup":false' >/dev/null && break
    [ "$i" -lt 20 ] || die "Der Server antwortet nicht auf https://$ADDR/"
    sleep 1
  done
  if [ "$PXE" = 1 ]; then
    sleep 2
    if vm 'pgrep -x dnsmasq >/dev/null'; then echo "PXE: läuft"; else echo "Hinweis: Der PXE-Server ist nicht gestartet, Grund siehe Einstellungen, PXE-Server."; fi
  fi
}

finish() { vm "sed -i '/pxekvm-setup\$/d' ~/.ssh/authorized_keys"; }

update() {
  ID=$UPDATE
  [[ $ID =~ ^[0-9]+$ ]] || die "VM-ID ungültig: $ID"
  qm status "$ID" 2>/dev/null | grep running >/dev/null || die "VM $ID läuft nicht."
  qm guest exec "$ID" -- test -x /usr/local/bin/pxekvm-server 2>/dev/null | grep '"exitcode" *: *0' >/dev/null || die "In VM $ID läuft kein PXE-KVM, oder der Gast-Agent antwortet nicht."
  say "PXE-KVM in VM $ID wird auf $(cat "$PKG/VERSION") aktualisiert"
  ssh_setup
  qm guest exec "$ID" -- sh -c "echo '$(cat "$WORK/key.pub")' >> /home/admin/.ssh/authorized_keys" >/dev/null
  ADDR=$(qm guest cmd "$ID" network-get-interfaces | grep -oE '"ip-address" *: *"[0-9.]+"' | grep -oE '[0-9.]+' | grep -v '^127\.' | awk 'NR==1')
  [ -n "$ADDR" ] || die "Die Adresse der VM ließ sich nicht ermitteln."
  if ! vm true; then die "Die VM ist unter $ADDR nicht per SSH erreichbar."; fi
  say "Installation"
  tar -C "$PKG" -cz . | vm 'rm -rf pxekvm && mkdir pxekvm && tar -xz -C pxekvm'
  local rc=0
  vm 'cd pxekvm && sudo bash install.sh && cd && rm -rf pxekvm' || rc=1
  finish
  [ $rc = 0 ] || die "Die Aktualisierung ist fehlgeschlagen."
}

main() {
  parse "$@"
  checks
  WORK=$(mktemp -d /var/tmp/pxekvm.XXXXXX)
  unpack
  if [ -n "$UPDATE" ]; then update; return; fi
  questions
  ssh_setup
  create_vm
  install_tool
  configure
  finish
  CREATED=''
  say "Fertig: https://$ADDR/"
  echo "  Benutzer   $ADMIN"
  if [ -n "$GENERATED" ]; then echo "  Passwort   $PASSWORD   (wird nur jetzt angezeigt)"; else echo "  Passwort   wie eingegeben"; fi
  echo "  Der Browser warnt einmal vor dem selbst signierten Zertifikat."
  [ "$IP" != dhcp ] || echo "  Bitte $ADDR im Router fest zuweisen, KVM-Boxen merken sich diese Adresse."
  echo "  Aktualisieren: bash NEUES-SETUP.sh --update $ID"
}

main "$@"
exit 0
