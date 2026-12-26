# PXE-KVM Server

Rechner im Browser bedienen, vom BIOS bis zum Desktop, und per Netzwerk neu installieren.

- **Konsole:** Bild, Tastatur und Maus über eine eigene KVM-Box an HDMI und USB. Das Video läuft per WebRTC direkt von der Box in den Browser.
- **Virtuelles Laufwerk und Power:** ISO als USB-Laufwerk einlegen, Rechner ein- und ausschalten, Reset.
- **PXE:** Debian, Ubuntu Server und Windows unbeaufsichtigt installieren. Der vorhandene DHCP-Server bleibt zuständig.
- **Proxmox-VMs:** Konsole, Power und Installation ohne Zusatzhardware.
- **SSH-Terminal** im Browser, Zwei-Faktor-Anmeldung, Nur-ansehen-Konten, Verlauf.

## Installation auf Proxmox

1. `pxekvm-vX.Y.Z.tar.gz` aus den [Releases](../../releases) laden und auf den Proxmox-Host kopieren:
   ```
   scp pxekvm-v0.1.0.tar.gz root@PROXMOX:
   ```
2. Auf dem Proxmox-Host als root:
   ```
   tar xzf pxekvm-v0.1.0.tar.gz && cd pxekvm
   bash create-vm.sh --storage local-lvm --bridge vmbr0 --ip 10.10.1.50/24 --gw 10.10.1.1
   ```
   Ohne `--ip` kommt die Adresse per DHCP. Weitere Optionen stehen am Anfang des Skripts.
3. Die angezeigte Adresse öffnen und mit dem Einrichtungscode das Administratorkonto anlegen. Der Browser warnt einmal vor dem selbst signierten Zertifikat.

Zum Ausprobieren ohne Hardware gibt es auf der Startseite einen **simulierten Rechner**.

In einer vorhandenen Debian- oder Ubuntu-VM genügt `sudo bash install.sh`. Dasselbe Skript **aktualisiert** auch: neues Paket entpacken und erneut ausführen, Daten und Einstellungen bleiben erhalten.

## PXE einschalten

Unter *Einstellungen* einschalten. Danach gilt:

- Nur Rechner mit einem bestätigten Auftrag werden installiert. Alle anderen starten von ihrer Festplatte.
- Die VM muss im selben Netz stehen wie die Rechner. Für andere VLANs im DHCP-Server als Netzwerk-Boot die IP der VM und die Datei `snponly-shim.efi` eintragen, für alte BIOS-Rechner `undionly.kpxe`.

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
| `create-vm.sh` auf echtem Proxmox | noch nicht getestet |
| vollständige Installation von Debian, Ubuntu, Windows | noch nicht getestet |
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
