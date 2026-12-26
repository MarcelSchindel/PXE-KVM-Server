#!/usr/bin/env bash
# Legt auf einem Proxmox-Host eine Debian-VM an und installiert den PXE-KVM Server darin.
# Aufruf auf dem Proxmox-Host im entpackten Release-Ordner:
#   bash create-vm.sh [--id 120] [--name pxekvm] [--storage local-lvm] [--bridge vmbr0] [--vlan 10]
#                     [--ip 10.10.1.50/24 --gw 10.10.1.1 [--dns 10.10.1.1]] [--cores 2] [--memory 2048] [--disk 64]
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
ID='' NAME=pxekvm STORAGE=local-lvm BRIDGE=vmbr0 VLAN='' IP=dhcp GW='' DNS='' CORES=2 MEM=2048 DISK=64
while [ $# -gt 0 ]; do
  [ $# -ge 2 ] || { echo "Für $1 fehlt der Wert."; exit 1; }
  case $1 in
    --id) ID=$2 ;; --name) NAME=$2 ;; --storage) STORAGE=$2 ;; --bridge) BRIDGE=$2 ;; --vlan) VLAN=$2 ;;
    --ip) IP=$2 ;; --gw) GW=$2 ;; --dns) DNS=$2 ;; --cores) CORES=$2 ;; --memory) MEM=$2 ;; --disk) DISK=$2 ;;
    *) echo "Unbekannte Option: $1"; exit 1 ;;
  esac
  shift 2
done
command -v qm >/dev/null || { echo "Dieses Skript läuft auf dem Proxmox-Host, nicht in einer VM."; exit 1; }
[ "$(id -u)" = 0 ] || { echo "Bitte als root ausführen."; exit 1; }
[ -x "$here/bin/pxekvm-server" ] || { echo "Bitte im entpackten Release-Ordner ausführen."; exit 1; }
pvesm status --storage "$STORAGE" >/dev/null || { echo "Storage $STORAGE gibt es nicht. Vorhanden:"; pvesm status; exit 1; }
[ -n "$ID" ] || ID=$(pvesh get /cluster/nextid)
if qm status "$ID" >/dev/null 2>&1; then echo "Die VM-ID $ID ist schon vergeben."; exit 1; fi

echo "Neue VM $ID ($NAME): $CORES Kerne, $MEM MB RAM, $DISK GB auf $STORAGE, Netz $BRIDGE${VLAN:+ VLAN $VLAN}, IP $IP"

img=debian-13-genericcloud-amd64.qcow2
base=https://cloud.debian.org/images/cloud/trixie/latest
work=$(mktemp -d)
created=''
cleanup() {
  code=$?
  rm -rf "$work"
  if [ $code -ne 0 ] && [ -n "$created" ]; then
    echo "Abgebrochen. Die unfertige VM lässt sich so entfernen: qm stop $ID; qm destroy $ID"
  fi
}
trap cleanup EXIT

echo "Debian-Image wird geladen ..."
curl -fL --progress-bar -o "$work/$img" "$base/$img"
curl -fsSL "$base/SHA512SUMS" | grep " $img\$" > "$work/sums"
(cd "$work" && sha512sum -c sums)

# Eigene Schlüssel des Hosts übernehmen, dazu ein Schlüssel nur für diese Installation
ssh-keygen -q -t ed25519 -N '' -C pxekvm-setup -f "$work/key"
cat "$work/key.pub" > "$work/keys"
if [ -s /root/.ssh/authorized_keys ]; then grep -E '^(ssh-|ecdsa-|sk-)' /root/.ssh/authorized_keys >> "$work/keys" || true; fi

net="virtio,bridge=$BRIDGE${VLAN:+,tag=$VLAN}"
qm create "$ID" --name "$NAME" --ostype l26 --cores "$CORES" --memory "$MEM" --cpu host --net0 "$net" \
  --scsihw virtio-scsi-single --agent enabled=1 --onboot 1 --serial0 socket --vga std >/dev/null
created=1
qm set "$ID" --scsi0 "$STORAGE:0,import-from=$work/$img,discard=on,iothread=1" >/dev/null
qm resize "$ID" scsi0 "${DISK}G" >/dev/null
qm set "$ID" --ide2 "$STORAGE:cloudinit" --boot order=scsi0 --ciuser admin --sshkeys "$work/keys" \
  --ipconfig0 "ip=$IP${GW:+,gw=$GW}" ${DNS:+--nameserver "$DNS"} >/dev/null
mac=$(qm config "$ID" | sed -n 's/^net0:.*virtio=\([0-9A-F:]*\).*/\1/p')
qm start "$ID"

addr=${IP%/*}
if [ "$IP" = dhcp ]; then
  echo "Warte auf die Adresse der VM ($mac) ..."
  addr=''
  sub=$(ip -4 -o addr show dev "$BRIDGE" 2>/dev/null | awk '{print $4; exit}')
  for _ in $(seq 1 60); do
    # Nachbarn im Netz ansprechen, damit die VM in der ARP-Tabelle auftaucht (nur /24)
    if [ -n "$sub" ] && [ -z "$VLAN" ]; then
      p=$(echo "${sub%/*}" | cut -d. -f1-3)
      for h in $(seq 1 254); do (ping -c1 -W1 "$p.$h" >/dev/null 2>&1 &) ; done
      wait || true
    fi
    sleep 3
    addr=$(ip -4 neigh | awk -v m="${mac,,}" 'tolower($0) ~ m && $1 ~ /^[0-9]/ {print $1; exit}')
    [ -n "$addr" ] && break
  done
  if [ -z "$addr" ]; then
    echo "Die Adresse der VM ließ sich nicht ermitteln. Bitte im Router nachsehen (MAC $mac)"
    read -r -p "IP-Adresse der VM: " addr
  fi
fi

s=(-i "$work/key" -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile="$work/known" -o ConnectTimeout=5 -o BatchMode=yes)
echo "Warte auf den Start der VM ($addr) ..."
for i in $(seq 1 60); do
  ssh "${s[@]}" "admin@$addr" true 2>/dev/null && break
  [ "$i" = 60 ] && { echo "Die VM ist per SSH nicht erreichbar."; exit 1; }
  sleep 3
done
ssh "${s[@]}" "admin@$addr" 'cloud-init status --wait >/dev/null 2>&1 || true'
echo "Server wird installiert ..."
tar -C "$here" -cz . | ssh "${s[@]}" "admin@$addr" 'rm -rf pxekvm && mkdir pxekvm && tar -xz -C pxekvm'
ssh "${s[@]}" "admin@$addr" 'sudo DEBIAN_FRONTEND=noninteractive apt-get update -qq && sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -qq qemu-guest-agent >/dev/null; sudo systemctl start qemu-guest-agent || true; sudo bash pxekvm/install.sh'

# Den Installationsschlüssel wieder entfernen
if [ "$(wc -l < "$work/keys")" -gt 1 ]; then
  sed 1d "$work/keys" > "$work/keep"
  qm set "$ID" --sshkeys "$work/keep" >/dev/null
  login="ssh admin@$addr"
else
  qm set "$ID" --delete sshkeys >/dev/null
  login="kein SSH-Schlüssel hinterlegt, Zugang über 'qm guest exec $ID'"
fi
ssh "${s[@]}" "admin@$addr" "sed -i '/pxekvm-setup\$/d' ~/.ssh/authorized_keys"
echo
echo "Fertig. VM $ID ist eingerichtet, Anmeldung in der VM: $login"
