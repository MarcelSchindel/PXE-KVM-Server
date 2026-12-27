<p align="center">
  <img src="docs/images/banner.en.png" alt="PXE-KVM – control machines in the browser, install them over the network">
</p>

<p align="center"><b>English</b> · <a href="README.de.md">Deutsch</a></p>

<p align="center">
  <a href="#installation"><b>Installation</b></a> ·
  <a href="#installing-a-machine">Installing a machine</a> ·
  <a href="#dual-boot">Dual boot</a> ·
  <a href="#on-your-phone">Phone</a> ·
  <a href="#building-a-kvm-box">KVM box</a> ·
  <a href="#what-has-been-tested">What has been tested</a> ·
  <a href="../../releases">Releases</a>
</p>

## What is this?

PXE-KVM combines two tools in one web app: a PXE server that installs machines over the network, and a KVM console that controls them in the browser, from the BIOS to the desktop. It runs as a VM on your Proxmox host.

- **Installs without questions.** Windows, Debian, Ubuntu, Fedora, CachyOS and more. The server downloads the images itself.
- **Nothing happens without your approval.** Only machines with a confirmed job are installed, all others only show the boot menu.
- **Stays at home.** No cloud, and your DHCP server stays in charge.
- **Proxmox VMs need no extra hardware.** Console, power and installation go through the Proxmox API.
- Also included: SSH terminal, ISO as a USB drive, two-factor login, view-only accounts and an activity log.

![Console of a simulated machine in the browser](docs/images/console.jpg)

> [!NOTE]
> **As of December 2026:** server and PXE are in use. The KVM box for physical machines is written, but has not run on real hardware yet. A simulated machine lets you try the console. The web interface is in German.

## Installation

Run this as root on the Proxmox host and answer the questions, Enter accepts the suggestion:

    wget https://github.com/MarcelSchindel/PXE-KVM-Server/releases/latest/download/pxekvm-setup.sh
    bash pxekvm-setup.sh

> [!IMPORTANT]
> The first release is still missing, until then this link does not work. If you do not want to wait, build the script yourself with `bash scripts/build-release.sh v0.4.0`, it ends up in `dist/`.

The script creates the VM, installs Debian and PXE-KVM, sets up your account, connects Proxmox and turns PXE on. A static IP address is best, because KVM boxes remember it.

**Updating:** download the new script and run `bash pxekvm-setup.sh --update 120` (120 = VM ID). Data and settings are kept.

<details>
<summary><b>Options, Proxmox permissions, removal, without Proxmox</b></summary>

- `--yes` skips the questions, `--help` shows all options.
- In Proxmox, the script creates the VM, the role `PXEKVM` and the user `pxekvm@pve` with a token. It may view, start and stop VMs, open their console and change their boot order. `--no-proxmox` leaves this out.
- Removal: `qm stop 120; qm destroy 120; pveum user delete pxekvm@pve; pveum role delete PXEKVM`
- In an existing Debian or Ubuntu VM: unpack `pxekvm-vX.Y.Z.tar.gz`, run `sudo bash install.sh` and create your account with the setup code it shows.

</details>

## Installing a machine

1. Download a template under **Images**.
2. Boot the machine from the network and press **W**, and it waits for you.
3. It appears in the overview under "Im Netzwerk entdeckt" (found on the network). Click **Installieren** and enter image, name and password. That is all.

![A machine found on the network waits for approval (made-up sample data)](docs/images/overview.jpg)

| Template | Installation |
|---|---|
| Debian, Ubuntu, Fedora, AlmaLinux, Rocky Linux, CentOS Stream, Kali | unattended, with a desktop if you like |
| CachyOS | unattended, with KDE Plasma or Hyprland |
| Windows 11 Enterprise, Windows Server 2025, 2022 and 2019 | unattended, official evaluation versions (90 or 180 days) in German or English |
| Linux Mint, Arch Linux | boots as a live system, you install on the console |
| your own Windows and Linux images | upload them or load them from an address |

### Boot menu

![Boot menu with live systems and tools](docs/images/boot-menu.png)

Machines without a job show this menu when they boot from the network, until you choose something. In the settings you can have them start from their own disk after a few seconds. That makes sense for machines without a screen that boot from the network first. Live systems you have downloaded, the memory test, device info and the iPXE shell start right from here. Installations always need approval in the browser. The memory test only works without Secure Boot.

> [!WARNING]
> Without dual boot, an installation erases the entire selected disk. If the machine has more than one, enter the right one or unplug the others.

<details>
<summary><b>Requirements and notes</b></summary>

- The VM must be on the same network as the machines. For other VLANs, set the VM's IP and the file `snponly-shim.efi` as network boot in your DHCP server, or `undionly.kpxe` for old BIOS machines.
- **CachyOS** needs at least 8 GB of RAM, and Secure Boot must be off. Kali does not boot with Secure Boot either.
- **Windows** needs UEFI, plus a network card and disk controller whose drivers are in the image. In Proxmox: network card `e1000e` and disk on `sata0`, and TPM 2.0 for Windows 11. The download needs about 18 GB of free space, 5 to 8 GB stay in use. Microsoft's terms apply.
- The answer file with the password hash (for Windows, the password) travels unencrypted through the local network, PXE leaves no other way. It is only available while the job runs. Best use an initial password and change it later.

</details>

## Dual boot

<img src="docs/images/dual-boot.jpg" alt="Install dialog with dual boot turned on" width="300" align="right">

**Windows is already there:** shrink the Windows partition in Disk Management and leave at least 20 GB free. When installing, choose "Vorhandenes System behalten" (keep the existing system). Linux goes into the free space, and a menu with both systems appears at startup.

**Empty machine:** install Windows first and fill in "Platz für Windows" (space for Windows). Then install Linux into the rest as described above.

PXE-KVM checks the disk before it installs. If space is missing or the situation is unclear, it stops without changing anything. Even so, back up first.

- Works with Debian, Kali, Ubuntu, Fedora, AlmaLinux, Rocky Linux and CentOS Stream, UEFI only.
- CachyOS only by hand: choose "Selbst auswählen (Live-System)".
- Back up your data and the BitLocker key first.

<br clear="right">

## On your phone

Open the address in Safari, tap **Share**, then **Add to Home Screen**. PXE-KVM then starts full screen like an app. In Chrome on Android, the menu item is also called "Add to Home screen".

![Overview, console with key bar and installation on a phone](docs/images/phone.jpg)

In the console, a tap is a click, holding is a right click, and two fingers scroll. The bar below has Ctrl, Alt, Esc, the F keys and the on-screen keyboard. To avoid the certificate warning, use your own certificate (see [Operation](#operation)).

## Building a KVM box

For physical machines, a small box sits on HDMI and USB. The video goes straight from the box to the browser over WebRTC.

| Board | Picture | Encoder |
|---|---|---|
| Radxa Rock 5B+, Orange Pi 5 Plus (RK3588, HDMI input on board) | up to 4K60 according to the data sheet | hardware |
| Raspberry Pi 4 or Zero 2 W with an HDMI-CSI bridge (TC358743) | up to 1080p50 | hardware |
| any Linux machine with an HDMI-USB grabber | depends on the grabber | software |

The box needs a 64-bit Debian (for RK3588, the manufacturer's image) and a USB port in device mode (OTG) for keyboard, mouse and drive. When you add a machine, the web interface shows the finished install command.

<details>
<summary><b>Power control and settings</b></summary>

- **Power (optional):** two optocouplers in parallel with the power and reset buttons, a third reads the power LED. Append the GPIO numbers to the command, for example `--gpio gpiochip0:23:27:24`. Never connect GPIO pins directly to the mainboard.
- **Settings:** `/etc/pxekvm/agent.json` (bit rate, frame rate, encoder, EDID). With `"encoder": "custom"` you can enter your own command that sends H.264 as RTP to `127.0.0.1:{port}`.
- UDP port 8189 of the box must be reachable from the browser.

</details>

## What has been tested

| Area | Status |
|---|---|
| Setup script, PXE boot, Debian installation | in use on a real Proxmox VE 9.3 |
| Installation in test VMs, UEFI with Secure Boot | Debian 12 and 13, Ubuntu 24.04 and 26.04, Fedora 45 (also with a desktop), AlmaLinux 9 and 10, Rocky Linux 9 and 10, CentOS Stream 10, Windows 11 Enterprise and LTSC, Windows Server 2019, 2022 and 2025 |
| the same without Secure Boot | Kali, CachyOS with KDE and with Hyprland (KDE also with legacy BIOS) |
| Live boot | Linux Mint, Arch Linux |
| Dual boot next to a real Windows Server 2022 in test VMs, Windows still starts from the menu afterwards | Debian 13, Ubuntu 26.04, Fedora 45, AlmaLinux 9 |
| Dual boot next to a mock Windows disk | also Debian 12, Ubuntu 24.04, Kali, Rocky Linux 10 |
| No free space or wrong partitioning | installation stops, the disk stays unchanged |
| Boot menu | UEFI and BIOS in test VMs, not on real hardware yet |
| Console in the browser (simulated machine) | 720p60, median 21 ms from picture to display on the same computer |
| Phone view | in a simulated phone, not on a real iPhone yet |
| Login, permissions, jobs, Proxmox API, SSH | automated tests, Proxmox against a mock |
| KVM box on real hardware, dual boot on a physical machine | not tested yet |

Ubuntu 24.04 and Fedora with a desktop ran with 11 GB of RAM. With 8 GB, Ubuntu 24.04 got stuck while loading.

## Operation

- Log: `journalctl -u pxekvm-server -f`, on the box `journalctl -u pxekvm-agent -f`
- Backup: `/var/lib/pxekvm` (without `images` if it gets too big) and `/etc/pxekvm`
- Your own certificate: set `"tlsCert"` and `"tlsKey"` in `/etc/pxekvm/server.json`, plus `"host"` with the name from the certificate. The service runs as user `pxekvm` and must be able to read the files.
- The server belongs on the internal network. From outside, use a VPN.

## What is where?

| Folder | Content |
|---|---|
| `internal/server` | server: PXE, images, jobs, Proxmox, login |
| `internal/agent` | software of the KVM box |
| `web/` | web interface (React) |
| `deploy/` | setup and install scripts |
| `scripts/` | build a release, check installations in test VMs |

## Development

    cd web && npm ci && npm run build && cd ..
    go test ./...
    bash scripts/build-release.sh dev

A release is made under *Actions, Release, Run workflow* with a version number such as `v0.4.0`.

## License

[MIT](LICENSE). Included third-party parts keep their own licenses: [iPXE](https://ipxe.org) and [wimboot](https://github.com/ipxe/wimboot) (GPL), Archivo (OFL). The memory test [Memtest86+](https://memtest.org) (GPL) comes from the Debian archive during installation. The Go and npm packages are listed in `go.mod` and `web/package.json`.

---

<p align="center">
  <img src="docs/images/symbol.svg" alt="" width="56"><br>
  <b>PXE-KVM</b> by Marcel Schindel<br>
  <sub>Private project, not affiliated with Proxmox, Microsoft or the Linux distributions mentioned.</sub>
</p>
