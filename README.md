# PXE-KVM Server

Rechner im Browser bedienen, vom BIOS bis zum Desktop, und per Netzwerk neu installieren.

- **Konsole:** Bild, Tastatur und Maus über eine eigene KVM-Box an HDMI und USB. Das Video läuft per WebRTC direkt von der Box in den Browser.
- **Virtuelles Laufwerk und Power:** ISO als USB-Laufwerk einlegen, Rechner ein- und ausschalten, Reset.
- **PXE:** Debian, Ubuntu Server und Windows unbeaufsichtigt installieren. Der vorhandene DHCP-Server bleibt zuständig.
- **Proxmox-VMs:** Konsole, Power und Installation ohne Zusatzhardware.
- **SSH-Terminal** im Browser, Zwei-Faktor-Anmeldung, Nur-ansehen-Konten, Verlauf.

## Installation auf Proxmox

Eine Datei erledigt alles: VM anlegen, Debian und PXE-KVM installieren, Konto anlegen, Proxmox anbinden und PXE einschalten.

1. `pxekvm-setup-vX.Y.Z.sh` aus den [Releases](../../releases) laden und auf den Proxmox-Host kopieren:
   ```
   scp pxekvm-setup-v0.3.0.sh root@PROXMOX:
   ```
2. Auf dem Proxmox-Host als root starten und die Fragen beantworten, Enter übernimmt den Vorschlag:
   ```
   bash pxekvm-setup-v0.3.0.sh
   ```

Eine feste IP-Adresse ist besser als DHCP, weil sich KVM-Boxen die Adresse merken. Ohne Fragen läuft es mit `--yes`, alle Optionen zeigt `--help`.

**Aktualisieren:** das neue Setup auf den Host kopieren und `bash pxekvm-setup-vX.Y.Z.sh --update 120` ausführen (120 = VM-ID). Daten und Einstellungen bleiben erhalten.

**In Proxmox angelegt werden** die VM, die Rolle `PXEKVM` und der Benutzer `pxekvm@pve` mit einem Token. Er darf VMs ansehen, starten, stoppen, ihre Konsole öffnen und ihre Boot-Reihenfolge ändern. Mit `--no-proxmox` entfällt das.

**Entfernen:** `qm stop 120; qm destroy 120; pveum user delete pxekvm@pve; pveum role delete PXEKVM`

Zum Ausprobieren ohne Hardware gibt es in der Oberfläche einen **simulierten Rechner**.

In einer vorhandenen Debian- oder Ubuntu-VM genügt `sudo bash install.sh` aus `pxekvm-vX.Y.Z.tar.gz`. Danach mit dem angezeigten Einrichtungscode das Konto anlegen.

## PXE

Das Setup schaltet PXE ein, ändern lässt es sich unter *Einstellungen*. Es gilt:

- Nur Rechner mit einem bestätigten Auftrag werden installiert. Alle anderen starten von ihrer Festplatte.
- Die VM muss im selben Netz stehen wie die Rechner. Für andere VLANs im DHCP-Server als Netzwerk-Boot die IP der VM und die Datei `snponly-shim.efi` eintragen, für alte BIOS-Rechner `undionly.kpxe`.

### Fertige Vorlagen

Unter *Images* lädt der Server die Dateien selbst beim Hersteller und nimmt dabei die aktuelle Version:

- **Linux, ohne Fragen:** Debian, Ubuntu, Fedora, AlmaLinux, Rocky Linux, CentOS Stream, Kali. Auf Wunsch mit grafischer Oberfläche.
- **Linux, von Hand:** Linux Mint und Arch Linux starten als Live-System, installiert wird auf der Konsole.
- **Windows, ohne Fragen:** die offiziellen Testversionen von Windows 11 Enterprise (90 Tage) und Windows Server 2025, 2022 und 2019 (180 Tage), auf Deutsch oder Englisch. Es gelten die Bedingungen von Microsoft. Andere Windows-ISOs lassen sich hochladen.

Windows braucht UEFI, eine Netzwerkkarte und einen Festplatten-Controller mit Treiber im Image. In Proxmox heißt das: Netzwerkkarte `e1000e` und Festplatte an `sata0`, Windows 11 zusätzlich mit TPM 2.0. Zum Laden müssen etwa 18 GB frei sein, danach bleiben 5 bis 8 GB belegt.

Die Antwortdatei mit dem Passwort-Hash (bei Windows dem Passwort) geht unverschlüsselt durchs lokale Netz, das ist bei PXE nicht anders möglich. Sie ist nur während des Auftrags abrufbar. Am besten ein Startpasswort verwenden und später ändern.

## KVM-Box bauen

| Board | Bild | Encoder |
|---|---|---|
| Radxa Rock 5B+, Orange Pi 5 Plus (RK3588, HDMI-Eingang an Bord) | laut Datenblatt bis 4K60 | Hardware |
| Raspberry Pi 4 oder Zero 2 W mit HDMI-CSI-Bridge (TC358743) | bis 1080p50 | Hardware |
| beliebiger Linux-Rechner mit HDMI-USB-Grabber | je nach Grabber | Software |

Die Box braucht ein 64-Bit-Debian (beim RK3588 das Image des Herstellers) und für Tastatur, Maus und Laufwerk einen USB-Anschluss im Gerätemodus (OTG). Beim Anlegen eines Rechners zeigt die Oberfläche den fertigen Installationsbefehl.

**Power-Steuerung (optional):** zwei Optokoppler parallel zu Power- und Reset-Taster, ein dritter liest die Power-LED. Die GPIO-Nummern an den Befehl anhängen, zum Beispiel `--gpio gpiochip0:23:27:24`. GPIO-Pins nie direkt mit dem Mainboard verbinden.

Einstellungen der Box: `/etc/pxekvm/agent.json` (Bitrate, Bildrate, Encoder, EDID). Mit `"encoder": "custom"` lässt sich ein eigener Befehl eintragen, der H.264 als RTP an `127.0.0.1:{port}` schickt. UDP-Port 8189 der Box muss vom Browser aus erreichbar sein.

## Was getestet ist

| Bereich | Stand |
|---|---|
| Konsole im Browser (simulierter Rechner) | getestet, 720p60, Median 21 ms vom Bild bis zur Anzeige auf demselben Rechner |
| PXE: BIOS, UEFI, UEFI mit Secure Boot, ProxyDHCP und Vorgabe durch fremden DHCP | getestet mit QEMU und signiertem Ubuntu-Kernel |
| Anmeldung, Rechte, Boot-Aufträge, Proxmox-Schnittstelle, SSH | automatische Tests, Proxmox gegen eine Nachbildung |
| Setup-Skript, PXE-Start und Debian-Installation | auf echtem Proxmox VE 9.3 im Einsatz |
| Installation per PXE mit den echten Images (Test-VMs auf GitHub) | Debian 13, auch mit Oberfläche, Ubuntu 26.04, Fedora 45, AlmaLinux 9, Rocky Linux 10, Windows 11 Enterprise und Windows Server 2022, alle unter UEFI mit Secure Boot, dazu Kali ohne Secure Boot; Live-Start von Linux Mint und Arch Linux |
| übrige Vorlagen | Download-Adressen und Prüfsummen geprüft, Installation nicht einzeln getestet. Ubuntu 24.04 blieb mit 8 GB RAM beim Laden stehen, Fedora mit Oberfläche beim Start des Installers |
| KVM-Box auf echter Hardware (Capture, Hardware-Encoder, USB-Gadget, GPIO) | noch nicht getestet |

## Betrieb

- Protokoll: `journalctl -u pxekvm-server -f`, auf der Box `journalctl -u pxekvm-agent -f`
- Sicherung: `/var/lib/pxekvm` (ohne `images`, falls zu groß) und `/etc/pxekvm`
- Eigenes Zertifikat: in `/etc/pxekvm/server.json` `"tlsCert"` und `"tlsKey"` setzen, dazu `"host"` mit dem Namen aus dem Zertifikat. Der Dienst läuft als Benutzer `pxekvm` und muss die Dateien lesen können.
- Der Server gehört ins interne Netz. Von außen nur per VPN zugreifen.

## Entwicklung

```
cd web && npm ci && npm run build && cd ..
go test ./...
bash scripts/build-release.sh dev
```

`internal/server` ist der zentrale Server, `internal/agent` die Firmware der KVM-Box, `web` die Oberfläche. Ein Release entsteht unter *Actions, Release, Run workflow* mit einer Versionsnummer wie `v0.1.0` oder durch einen Tag `v*`.
