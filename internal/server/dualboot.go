package server

// minFree ist der freie Platz in GB, den ein zweites System mindestens braucht.
const minFree = "20"

// failReasons sind die Gründe, die ein Installer mit /failed?grund=… melden kann.
var failReasons = map[string]string{
	"platz":  "Kein zusammenhängender freier Platz ab " + minFree + " GB gefunden. Es wurde nichts verändert. Verkleinere zuerst die Partition des vorhandenen Systems",
	"platte": "Der größte freie Platz liegt nicht auf der gewählten Festplatte. Es wurde nichts verändert",
	"leer":   "Im Rechner steckt noch eine Festplatte ohne Partitionen, sie könnte überschrieben werden. Es wurde nichts verändert. Zieh sie ab oder lege darauf eine Partition an",
	"bios":   "Der Rechner ist nicht per UEFI gestartet. Ein vorhandenes System lässt sich nur unter UEFI behalten. Es wurde nichts verändert",
	"weg":    "Der Installer wollte eine vorhandene Partition entfernen und wurde angehalten. Es wurde nichts verändert",
	"disk":   "Keine passende Festplatte gefunden. Es wurde nichts verändert",
}

// keepScript sucht den größten freien Bereich auf Platten, die schon Partitionen haben,
// und setzt D auf den Namen dieser Platte. Passt etwas nicht, meldet es den Grund und
// bleibt stehen, damit kein Installer auf eigene Faust weitermacht. Läuft auch in busybox.
const keepScript = `W="{{.P.Disk}}"
[ -z "$W" ] || W=$(readlink -f "$W")
abbruch() { echo "PXE-KVM: Abbruch, $1"; wget -q -O /dev/null "{{.Boot}}/failed?grund=$1" || curl -fsS "{{.Boot}}/failed?grund=$1"; while :; do sleep 60; done; }
[ -d /sys/firmware/efi ] || abbruch bios
D=; G=0; L=0
for b in /sys/block/*; do
  n=${b##*/}
  case $n in loop*|ram*|zram*|sr*|fd*|dm-*|md*) continue ;; esac
  [ "$(cat $b/removable)" = 0 ] || continue
  t=0; z=$(cat $b/size)
  for p in $b/$n*; do
    [ -f $p/start ] || continue
    t=1; e=$(($(cat $p/start) + $(cat $p/size))); x=$z
    for q in $b/$n*; do
      [ -f $q/start ] || continue
      s=$(cat $q/start)
      if [ $s -ge $e ] && [ $s -lt $x ]; then x=$s; fi
    done
    g=$(((x - e) / 2097152))
    if [ $g -gt $G ]; then G=$g; D=$n; fi
  done
  # Platten ohne Partitionen: Einige Installer würden sie dem freien Platz vorziehen.
  z=$((z / 2097152)); if [ $t = 0 ] && [ $z -gt $L ]; then L=$z; fi
done
[ $G -ge ` + minFree + ` ] || abbruch platz
[ $L -lt $G ] || abbruch leer
[ -z "$W" ] || [ "$W" = "/dev/$D" ] || abbruch platte
`

// guardScript läuft im Debian-Installer unmittelbar bevor dieser die Aufteilung auf die Platte schreibt.
// Fehlt darin eine Partition, die es vorher gab, hält es ihn an. Ist nämlich partman-auto/method gesetzt
// und nur eine Platte da, ignoriert der Installer biggest_free und würde alles löschen.
const guardScript = `#!/bin/sh
. /lib/partman/lib/base.sh
neu=" "; platten=" "
for dev in $DEVICES/*; do
  [ -d "$dev" ] || continue
  cd $dev
  platten="$platten$(cat device) "
  open_dialog PARTITIONS
  while { read_line num id size type fs path name; [ "$id" ]; }; do
    [ "$fs" = free ] || neu="$neu${id%-*} "
  done
  close_dialog
done
for p in /sys/block/*/*/start; do
  b=${p%/*/start}
  case $platten in *" /dev/${b##*/} "*) ;; *) continue ;; esac
  case $neu in *" $(($(cat $p) * 512)) "*) ;; *)
    wget -q -O /dev/null "{{.Boot}}/failed?grund=weg"
    while :; do sleep 60; done ;;
  esac
done
exit 0
`

// cachyScript läuft im Live-System von CachyOS und startet dessen eigenen Installer ohne Rückfragen.
const cachyScript = `#!/bin/bash
# von PXE-KVM erzeugt
exec > >(tee /run/pxekvm.log > /dev/tty1) 2>&1
melden() { curl -fsS --retry 5 "{{.Boot}}/$1" > /dev/null; }
scheitern() { melden "failed$1"; echo; echo "Die Installation ist gescheitert. Eine Anmeldung ist mit Alt+F2 möglich."; exit 1; }
echo; echo "PXE-KVM: CachyOS wird auf {{.P.Hostname}} installiert"
systemctl start systemd-timesyncd pacman-init 2>/dev/null
getent hosts cachyos.org > /dev/null || { rm -f /etc/resolv.conf; printf 'nameserver %s\n' $(ip -4 route | awk '/^default/ {print $3; exit}') 9.9.9.9 > /etc/resolv.conf; }
D="{{.P.Disk}}"
[ -n "$D" ] || D=$(lsblk -bdnpo NAME,TYPE,RM,RO,SIZE | awk '$2=="disk" && $3==0 && $4==0 && $5>8e9 && $1 !~ /zram|loop/ && !n++ {print $1}')
[ -b "$D" ] || scheitern '?grund=disk'
D=$(readlink -f "$D")
# Der Installer auf dem ISO kann Pakete verlangen, die es nicht mehr gibt. Deshalb zuerst aktualisieren.
pacman -Sy --noconfirm --needed archlinux-keyring cachyos-keyring cachyos-cli-installer-new
# Die Version auf dem ISO verlangt btrfs-assistant-git, das Paket heißt inzwischen btrfs-assistant.
if ! pacman -Si btrfs-assistant-git > /dev/null 2>&1 && [ ! -e /usr/bin/pacstrap.echt ]; then
  mv /usr/bin/pacstrap /usr/bin/pacstrap.echt
  printf '#!/bin/bash\nexec /usr/bin/pacstrap.echt "${@/#btrfs-assistant-git/btrfs-assistant}"\n' > /usr/bin/pacstrap
  chmod 755 /usr/bin/pacstrap
fi
LOADER=grub; [ -d /sys/firmware/efi ] && LOADER=systemd-boot
# Der Installer braucht ein Klartext-Kennwort. Er bekommt ein zufälliges, danach wird der Hash gesetzt.
Z=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')
umask 077
cat > /run/nachher.sh <<'SH'
#!/bin/bash
R=$1
usermod -R "$R" -p '{{.P.Hash}}' '{{.P.Username}}'
usermod -R "$R" -p '!' root
arch-chroot "$R" pacman -S --noconfirm --needed openssh
arch-chroot "$R" systemctl enable sshd
arch-chroot "$R" ufw allow 22/tcp
{{if .P.SSHKey}}H=$(awk -F: '$1=="{{.P.Username}}" {print $6}' "$R/etc/passwd")
mkdir -p "$R$H/.ssh"; echo '{{.P.SSHKey}}' > "$R$H/.ssh/authorized_keys"
chmod 700 "$R$H/.ssh"; chmod 600 "$R$H/.ssh/authorized_keys"
arch-chroot "$R" chown -R '{{.P.Username}}:' "$H/.ssh"
{{end}}exit 0
SH
chmod 700 /run/nachher.sh
cat > /run/cachyos.json <<JSON
{
  "install_type": "simple", "headless_mode": true, "allow_auto_partition": true,
  "device": "$D", "fs_name": "btrfs", "bootloader": "$LOADER",
  "hostname": "{{.P.Hostname}}", "locale": "de_DE.UTF-8", "xkbmap": "de", "timezone": "Europe/Berlin",
  "user_name": "{{.P.Username}}", "user_pass": "$Z", "user_shell": "/usr/bin/fish", "root_pass": "$Z",
  "desktop": "{{.P.Env}}", "carry_network": false, "post_install": "/run/nachher.sh"
}
JSON
umask 022 # sonst erbt das neue System die strengen Rechte und startet nicht richtig
cachyos-installer --config /run/cachyos.json < /dev/tty1 || scheitern ''
melden done
echo; echo "Fertig, Neustart ..."
sleep 3
systemctl reboot
`

// CachyUnit ist der Dienst, der im Live-System das Installationsskript holt und startet.
// Er wird als Zugangsdatum auf der Kernel-Zeile übergeben und braucht dort keine Anführungszeichen.
func (v bootVars) CachyUnit() string {
	get := "curl -fsS -m 20 " + v.Boot + "/cachyos.sh -o /run/p.sh"
	// Kommt der NetworkManager nach dem Start aus dem Netz nicht wieder hoch, holt dhcpcd die Adresse.
	return "[Service]\nExecStart=/usr/bin/bash -c '" +
		"for i in 1 2 3 4 5 6 7 8 9; do " + get + " && exec bash /run/p.sh; sleep 3; done; " +
		"systemctl stop NetworkManager systemd-networkd; dhcpcd -4 -w -t 60; " +
		"until " + get + "; do sleep 3; done; exec bash /run/p.sh'\n"
}
