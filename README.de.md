<p align="center">
  <img src="docs/images/banner.de.png" alt="PXE-KVM – Rechner im Browser bedienen und per Netzwerk installieren">
</p>

<p align="center"><a href="README.md">English</a> · <b>Deutsch</b></p>

<p align="center">
  <a href="#installation"><b>Installation</b></a> ·
  <a href="#rechner-installieren">Rechner installieren</a> ·
  <a href="#dual-boot">Dual-Boot</a> ·
  <a href="#auf-dem-handy">Handy</a> ·
  <a href="#kvm-box-bauen">KVM-Box</a> ·
  <a href="#was-getestet-ist">Was getestet ist</a> ·
  <a href="../../releases">Releases</a>
</p>

## Was ist das?

PXE-KVM vereint zwei Werkzeuge in einer Web-App: einen PXE-Server, der Rechner über das Netzwerk installiert, und eine KVM-Konsole, die sie im Browser bedient, vom BIOS bis zum Desktop. Es läuft als VM auf deinem Proxmox-Host.

- **Ohne Fragen installieren.** Windows, Debian, Ubuntu, Fedora, CachyOS und andere, die Images lädt der Server selbst.
- **Nichts passiert ohne Freigabe.** Nur Rechner mit einem bestätigten Auftrag werden installiert, alle anderen zeigen nur das Startmenü.
- **Bleibt zu Hause.** Keine Cloud, und dein DHCP-Server bleibt zuständig.
- **Proxmox-VMs ohne Zusatzhardware.** Konsole, Power und Installation laufen über die Proxmox-Schnittstelle.
- Dazu SSH-Terminal, ISO als USB-Laufwerk, Zwei-Faktor-Anmeldung, Nur-ansehen-Konten und Verlauf.

![Konsole eines simulierten Rechners im Browser](docs/images/console.jpg)

> [!NOTE]
> **Stand Dezember 2026:** Server und PXE sind im Einsatz. Die KVM-Box für echte Rechner ist programmiert, lief aber noch auf keiner echten Hardware. Zum Ausprobieren gibt es einen simulierten Rechner. Die Oberfläche ist auf Deutsch.

## Installation

Auf dem Proxmox-Host als root ausführen und die Fragen beantworten, Enter übernimmt den Vorschlag:

    wget https://github.com/MarcelSchindel/PXE-KVM-Server/releases/latest/download/pxekvm-setup.sh
    bash pxekvm-setup.sh

> [!IMPORTANT]
> Das erste Release fehlt noch, bis dahin funktioniert dieser Link nicht. Wer nicht warten will, baut das Skript mit `bash scripts/build-release.sh v0.4.0` selbst, es liegt danach in `dist/`.

Das Skript legt die VM an, installiert Debian und PXE-KVM, legt dein Konto an, bindet Proxmox an und schaltet PXE ein. Gib der VM am besten eine feste IP-Adresse, weil sich KVM-Boxen die Adresse merken.

**Aktualisieren:** das neue Skript laden und `bash pxekvm-setup.sh --update 120` ausführen (120 = VM-ID). Daten und Einstellungen bleiben erhalten.

<details>
<summary><b>Optionen, Rechte in Proxmox, Entfernen, ohne Proxmox</b></summary>

- Ohne Fragen läuft es mit `--yes`, alle Optionen zeigt `--help`.
- In Proxmox entstehen die VM, die Rolle `PXEKVM` und der Benutzer `pxekvm@pve` mit einem Token. Er darf VMs ansehen, starten, stoppen, ihre Konsole öffnen und ihre Boot-Reihenfolge ändern. Mit `--no-proxmox` entfällt das.
- Entfernen: `qm stop 120; qm destroy 120; pveum user delete pxekvm@pve; pveum role delete PXEKVM`
- In einer vorhandenen Debian- oder Ubuntu-VM: `pxekvm-vX.Y.Z.tar.gz` entpacken, `sudo bash install.sh` ausführen und mit dem angezeigten Einrichtungscode das Konto anlegen.

</details>

## Rechner installieren

1. Unter **Images** eine Vorlage laden.
2. Den Rechner über das Netzwerk starten und **W** drücken, dann wartet er auf dich.
3. In der Übersicht steht er unter „Im Netzwerk entdeckt“. **Installieren** klicken, Image, Name und Passwort angeben, fertig.

![Ein entdeckter Rechner wartet auf die Freigabe (erfundene Beispieldaten)](docs/images/overview.jpg)

| Vorlage | Installation |
|---|---|
| Debian, Ubuntu, Fedora, AlmaLinux, Rocky Linux, CentOS Stream, Kali | ohne Fragen, auf Wunsch mit grafischer Oberfläche |
| CachyOS | ohne Fragen, mit KDE Plasma oder Hyprland |
| Windows 11 Enterprise, Windows Server 2025, 2022 und 2019 | ohne Fragen, offizielle Testversionen (90 oder 180 Tage) auf Deutsch oder Englisch |
| Linux Mint, Arch Linux | startet als Live-System, Installation auf der Konsole |
| eigene Windows- und Linux-Images | hochladen oder von einer Adresse laden |

### Startmenü

![Startmenü mit Live-Systemen und Werkzeugen](docs/images/boot-menu.png)

Rechner ohne Auftrag zeigen beim Netzwerk-Start dieses Menü, bis du etwas auswählst. In den Einstellungen kannst du festlegen, dass sie nach einigen Sekunden von selbst von der Festplatte starten. Das ist sinnvoll für Rechner ohne Bildschirm, bei denen das Netzwerk an erster Stelle steht. Geladene Live-Systeme, Speichertest, Geräteinfos und iPXE-Konsole gehen direkt von hier, Installationen nur mit Freigabe im Browser. Den Speichertest gibt es nur ohne Secure Boot.

> [!WARNING]
> Ohne Dual-Boot löscht eine Installation die ganze gewählte Festplatte. Hat der Rechner mehrere, gib die richtige an oder zieh die anderen ab.

<details>
<summary><b>Voraussetzungen und Hinweise</b></summary>

- Die VM muss im selben Netz stehen wie die Rechner. Für andere VLANs im DHCP-Server als Netzwerk-Boot die IP der VM und die Datei `snponly-shim.efi` eintragen, für alte BIOS-Rechner `undionly.kpxe`.
- **CachyOS** braucht mindestens 8 GB RAM, Secure Boot muss aus sein. Auch Kali startet nicht mit Secure Boot.
- **Windows** braucht UEFI sowie eine Netzwerkkarte und einen Festplatten-Controller mit Treiber im Image. In Proxmox: Netzwerkkarte `e1000e` und Festplatte an `sata0`, Windows 11 zusätzlich mit TPM 2.0. Zum Laden müssen etwa 18 GB frei sein, danach bleiben 5 bis 8 GB belegt. Es gelten die Bedingungen von Microsoft.
- Die Antwortdatei mit dem Passwort-Hash (bei Windows dem Passwort) geht unverschlüsselt durchs lokale Netz, das ist bei PXE nicht anders möglich. Sie ist nur während des Auftrags abrufbar. Am besten ein Startpasswort verwenden und später ändern.

</details>

## Dual-Boot

<img src="docs/images/dual-boot.jpg" alt="Installationsdialog mit eingeschaltetem Dual-Boot" width="300" align="right">

**Windows ist schon da:** Verkleinere die Windows-Partition in der Datenträgerverwaltung und lass mindestens 20 GB frei. Wähle beim Installieren „Vorhandenes System behalten“. Linux kommt in den freien Platz, beim Start erscheint ein Menü mit beiden Systemen.

**Leerer Rechner:** Installiere zuerst Windows und trage „Platz für Windows“ ein. Danach installierst du Linux wie oben in den Rest.

Vor dem Installieren prüft PXE-KVM die Festplatte. Fehlt der Platz oder ist die Lage nicht eindeutig, bricht es ab, ohne etwas zu ändern. Trotzdem gilt: vorher sichern.

- Geht mit Debian, Kali, Ubuntu, Fedora, AlmaLinux, Rocky Linux und CentOS Stream, nur unter UEFI.
- CachyOS geht nur von Hand: „Selbst auswählen (Live-System)“ nehmen.
- Sichere vorher deine Daten und den BitLocker-Schlüssel.

<br clear="right">

## Auf dem Handy

Öffne die Adresse in Safari, tippe auf **Teilen** und dann auf **Zum Home-Bildschirm**. PXE-KVM startet danach wie eine App im Vollbild. In Chrome auf Android heißt der Punkt „Zum Startbildschirm hinzufügen“.

![Übersicht, Konsole mit Tastenleiste und Installation auf dem Handy](docs/images/phone.jpg)

In der Konsole ist Tippen ein Klick, Halten ein Rechtsklick und zwei Finger scrollen. Die Leiste darunter hat Strg, Alt, Esc, F-Tasten und die Bildschirmtastatur. Damit keine Zertifikatswarnung erscheint, hinterlege ein eigenes Zertifikat (siehe [Betrieb](#betrieb)).

## KVM-Box bauen

Für echte Rechner sitzt eine kleine Box an HDMI und USB. Das Video läuft per WebRTC direkt von der Box in den Browser.

| Board | Bild | Encoder |
|---|---|---|
| Radxa Rock 5B+, Orange Pi 5 Plus (RK3588, HDMI-Eingang an Bord) | laut Datenblatt bis 4K60 | Hardware |
| Raspberry Pi 4 oder Zero 2 W mit HDMI-CSI-Bridge (TC358743) | bis 1080p50 | Hardware |
| beliebiger Linux-Rechner mit HDMI-USB-Grabber | je nach Grabber | Software |

Die Box braucht ein 64-Bit-Debian (beim RK3588 das Image des Herstellers) und für Tastatur, Maus und Laufwerk einen USB-Anschluss im Gerätemodus (OTG). Beim Anlegen eines Rechners zeigt die Oberfläche den fertigen Installationsbefehl.

<details>
<summary><b>Power-Steuerung und Einstellungen</b></summary>

- **Power (optional):** zwei Optokoppler parallel zu Power- und Reset-Taster, ein dritter liest die Power-LED. Die GPIO-Nummern an den Befehl anhängen, zum Beispiel `--gpio gpiochip0:23:27:24`. GPIO-Pins nie direkt mit dem Mainboard verbinden.
- **Einstellungen:** `/etc/pxekvm/agent.json` (Bitrate, Bildrate, Encoder, EDID). Mit `"encoder": "custom"` lässt sich ein eigener Befehl eintragen, der H.264 als RTP an `127.0.0.1:{port}` schickt.
- UDP-Port 8189 der Box muss vom Browser aus erreichbar sein.

</details>

## Was getestet ist

| Bereich | Stand |
|---|---|
| Setup-Skript, PXE-Start, Debian-Installation | auf echtem Proxmox VE 9.3 im Einsatz |
| Installation in Test-VMs, UEFI mit Secure Boot | Debian 12 und 13, Ubuntu 24.04 und 26.04, Fedora 45 (auch mit Oberfläche), AlmaLinux 9 und 10, Rocky Linux 9 und 10, CentOS Stream 10, Windows 11 Enterprise und LTSC, Windows Server 2019, 2022 und 2025 |
| dasselbe ohne Secure Boot | Kali, CachyOS mit KDE und mit Hyprland (KDE auch mit altem BIOS) |
| Live-Start | Linux Mint, Arch Linux |
| Dual-Boot neben echtem Windows Server 2022 in Test-VMs, danach startet auch Windows über das Menü | Debian 13, Ubuntu 26.04, Fedora 45, AlmaLinux 9 |
| Dual-Boot neben einer nachgebildeten Windows-Platte | dazu Debian 12, Ubuntu 24.04, Kali, Rocky Linux 10 |
| Kein freier Platz oder falsche Aufteilung | Installation bricht ab, Platte bleibt unverändert |
| Startmenü | UEFI und BIOS in Test-VMs, auf echter Hardware noch nicht |
| Konsole im Browser (simulierter Rechner) | 720p60, Median 21 ms vom Bild bis zur Anzeige auf demselben Rechner |
| Handy-Ansicht | in einem simulierten Handy, noch nicht auf einem echten iPhone |
| Anmeldung, Rechte, Aufträge, Proxmox-Schnittstelle, SSH | automatische Tests, Proxmox gegen eine Nachbildung |
| KVM-Box auf echter Hardware, Dual-Boot auf einem echten Rechner | noch nicht getestet |

Ubuntu 24.04 und Fedora mit Oberfläche liefen mit 11 GB RAM. Mit 8 GB blieb Ubuntu 24.04 beim Laden stehen.

## Betrieb

- Protokoll: `journalctl -u pxekvm-server -f`, auf der Box `journalctl -u pxekvm-agent -f`
- Sicherung: `/var/lib/pxekvm` (ohne `images`, falls zu groß) und `/etc/pxekvm`
- Eigenes Zertifikat: in `/etc/pxekvm/server.json` `"tlsCert"` und `"tlsKey"` setzen, dazu `"host"` mit dem Namen aus dem Zertifikat. Der Dienst läuft als Benutzer `pxekvm` und muss die Dateien lesen können.
- Der Server gehört ins interne Netz. Von außen nur per VPN zugreifen.

## Was ist wo?

| Ordner | Inhalt |
|---|---|
| `internal/server` | Server: PXE, Images, Aufträge, Proxmox, Anmeldung |
| `internal/agent` | Software der KVM-Box |
| `web/` | Oberfläche (React) |
| `deploy/` | Setup- und Installationsskripte |
| `scripts/` | Release bauen, Installationen in Test-VMs prüfen |

## Entwicklung

    cd web && npm ci && npm run build && cd ..
    go test ./...
    bash scripts/build-release.sh dev

Ein Release entsteht unter *Actions, Release, Run workflow* mit einer Versionsnummer wie `v0.4.0`.

## Lizenz

[MIT](LICENSE). Enthaltene fremde Teile behalten ihre eigenen Lizenzen: [iPXE](https://ipxe.org) und [wimboot](https://github.com/ipxe/wimboot) (GPL), Archivo (OFL). Der Speichertest [Memtest86+](https://memtest.org) (GPL) kommt bei der Installation aus dem Debian-Archiv. Die Go- und npm-Pakete stehen in `go.mod` und `web/package.json`.

---

<p align="center">
  <img src="docs/images/symbol.svg" alt="" width="56"><br>
  <b>PXE-KVM</b> von Marcel Schindel<br>
  <sub>Privates Projekt, ohne Verbindung zu Proxmox, Microsoft oder den genannten Linux-Distributionen.</sub>
</p>
