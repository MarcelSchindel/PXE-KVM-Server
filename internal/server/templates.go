package server

// Ubuntu und Mint laden das ISO in den RAM. initramfs_options erlaubt dafür 90 % statt 50 %,
// Kernel vor 6.18 übergehen die Angabe.
//
// ipxeScripts startet je Image-Art den passenden Installer.
// "shim" ist nur unter UEFI nötig: Es bringt den Schlüssel der Distribution mit,
// damit ihr signierter Kernel auch mit aktivem Secure Boot startet.
var ipxeScripts = map[string]string{
	"debian": `#!ipxe
echo PXE-KVM: {{.Name}}, Debian wird geladen
iseq ${platform} efi && shim {{.Files}}/shimx64.efi ||
kernel {{.Files}}/linux initrd=initrd.gz auto=true priority=critical interface=auto BOOTIF=01-${netX/mac:hexhyp} url={{.Boot}}/preseed.cfg hostname={{.P.Hostname}} domain= locale=de_DE.UTF-8 keymap=de --- quiet || goto fail
initrd --name initrd.gz {{.Files}}/initrd.gz || goto fail
boot || goto fail
:fail
echo Laden fehlgeschlagen, Neustart in 10 Sekunden
sleep 10
reboot
`,
	"ubuntu": `#!ipxe
echo PXE-KVM: {{.Name}}, Ubuntu wird geladen
iseq ${platform} efi && shim {{.Files}}/shimx64.efi ||
kernel {{.Files}}/vmlinuz initrd=initrd ip=dhcp url={{.Files}}/image.iso autoinstall ds=nocloud-net;s={{.Boot}}/ cloud-config-url=/dev/null initramfs_options=size=90%{{if .P.Keep}} subiquity-storage-version=2{{end}} --- quiet || goto fail
initrd --name initrd {{.Files}}/initrd || goto fail
boot || goto fail
:fail
echo Laden fehlgeschlagen, Neustart in 10 Sekunden
sleep 10
reboot
`,
	"kickstart": `#!ipxe
echo PXE-KVM: {{.Name}}, Installer wird geladen
iseq ${platform} efi && shim {{.Files}}/shimx64.efi ||
kernel {{.Files}}/vmlinuz initrd=initrd.img ip=dhcp inst.stage2={{.Files}} inst.ks={{.Boot}}/ks.cfg quiet || goto fail
initrd --name initrd.img {{.Files}}/initrd.img || goto fail
boot || goto fail
:fail
echo Laden fehlgeschlagen, Neustart in 10 Sekunden
sleep 10
reboot
`,
	"live": `#!ipxe
echo PXE-KVM: {{.Name}}, Live-System wird geladen
iseq ${platform} efi && shim {{.Files}}/shimx64.efi ||
{{if eq .Spec.Distro "arch" -}}
kernel {{.Files}}/vmlinuz initrd=initrd archisobasedir=arch archiso_http_srv={{.Files}}/iso/ ip=dhcp net.ifnames=0 BOOTIF=01-${netX/mac:hexhyp} cms_verify=n || goto fail
{{- else -}}
kernel {{.Files}}/vmlinuz initrd=initrd boot=casper ip=dhcp url={{.Files}}/image.iso locale=de_DE.UTF-8 console-setup/layoutcode=de initramfs_options=size=90% --- quiet splash || goto fail
{{- end}}
initrd --name initrd {{.Files}}/initrd || goto fail
boot || goto fail
:fail
echo Laden fehlgeschlagen, Neustart in 10 Sekunden
sleep 10
reboot
`,
	"cachyos": `#!ipxe
echo PXE-KVM: {{.Name}}, CachyOS wird geladen
kernel {{.Files}}/vmlinuz initrd=initrd archisobasedir=arch archiso_http_srv={{.Files}}/iso/ ip=dhcp net.ifnames=0 BOOTIF=01-${netX/mac:hexhyp} cms_verify=n cow_spacesize=10G module_blacklist=pcspkr{{if ne .P.Env "live"}} systemd.unit=multi-user.target systemd.wants=pxekvm.service systemd.set_credential_binary=systemd.extra-unit.pxekvm.service:{{b64 .CachyUnit}}{{end}} || goto fail
initrd --name initrd {{.Files}}/initrd || goto fail
boot || goto fail
:fail
echo Laden fehlgeschlagen, Neustart in 10 Sekunden
sleep 10
reboot
`,
	"windows": `#!ipxe
echo PXE-KVM: {{.Name}}, Windows wird geladen
kernel {{.Server}}/ipxe/wimboot || goto fail
initrd --name install.bat {{.Boot}}/install.bat install.bat || goto fail
initrd --name winpeshl.ini {{.Boot}}/winpeshl.ini winpeshl.ini || goto fail
initrd --name unattend.xml {{.Boot}}/unattend.xml unattend.xml || goto fail
initrd --name bcd {{.Files}}/iso/{{.Spec.BCD}} BCD || goto fail
initrd --name boot.sdi {{.Files}}/iso/{{.Spec.SDI}} boot.sdi || goto fail
initrd --name boot.wim {{.Files}}/iso/{{.Spec.WIM}} boot.wim || goto fail
boot || goto fail
:fail
echo Laden fehlgeschlagen, Neustart in 10 Sekunden
sleep 10
reboot
`,
	"linux": `#!ipxe
echo PXE-KVM: {{.Name}}
kernel {{.Files}}/kernel initrd=initrd {{.Spec.Cmdline}} || goto fail
initrd --name initrd {{.Files}}/initrd || goto fail
boot || goto fail
:fail
echo Laden fehlgeschlagen, Neustart in 10 Sekunden
sleep 10
reboot
`,
}

var answerFiles = map[string]map[string]string{
	"debian": {"preseed.cfg": `d-i debian-installer/locale string de_DE.UTF-8
d-i keyboard-configuration/xkb-keymap select de
d-i netcfg/choose_interface select auto
d-i netcfg/get_hostname string {{.P.Hostname}}
d-i netcfg/get_domain string
d-i netcfg/hostname string {{.P.Hostname}}
d-i hw-detect/load_firmware boolean true

d-i mirror/country string manual
{{if eq .Spec.Distro "kali"}}d-i mirror/http/hostname string http.kali.org
d-i mirror/http/directory string /kali
d-i mirror/suite string kali-rolling
{{else}}d-i mirror/http/hostname string deb.debian.org
d-i mirror/http/directory string /debian
{{end}}d-i mirror/http/proxy string

d-i passwd/root-login boolean false
d-i passwd/user-fullname string {{.P.Username}}
d-i passwd/username string {{.P.Username}}
d-i passwd/user-password-crypted password {{.P.Hash}}

d-i clock-setup/utc boolean true
d-i time/zone string Europe/Berlin
d-i clock-setup/ntp boolean true

{{if .P.Keep}}d-i partman/early_command string wget -q -O /tmp/platz.sh {{.Boot}}/platz.sh && sh /tmp/platz.sh && wget -q -O /lib/partman/commit.d/00pxekvm {{.Boot}}/wache.sh && chmod 755 /lib/partman/commit.d/00pxekvm || sleep 999999
d-i partman-auto/init_automatically_partition select biggest_free
{{else}}{{if .P.Disk}}d-i partman-auto/disk string {{.P.Disk}}
d-i grub-installer/bootdev string {{.P.Disk}}
{{else}}d-i partman/early_command string for D in $(list-devices disk); do [ "$(cat /sys/block/${D##*/}/size)" -lt 16000000 ] || break; done; debconf-set partman-auto/disk "$D"; debconf-set grub-installer/bootdev "$D"
{{end}}d-i partman-auto/method string regular
d-i partman-lvm/device_remove_lvm boolean true
d-i partman-md/device_remove_md boolean true
d-i partman-partitioning/confirm_write_new_label boolean true
{{end}}d-i partman-auto/choose_recipe select atomic
d-i partman/choose_partition select finish
d-i partman/confirm boolean true
d-i partman/confirm_nooverwrite boolean true
d-i partman-efi/non_efi_system boolean true

d-i apt-setup/cdrom/set-first boolean false
{{if eq .Spec.Distro "kali"}}tasksel tasksel/first multiselect standard
d-i pkgsel/include string sudo curl{{if .P.Keep}} os-prober{{end}} openssh-server network-manager kali-linux-default{{if .P.Desktop}} kali-desktop-xfce{{end}}
{{else}}tasksel tasksel/first multiselect standard, ssh-server{{if .P.Desktop}}, desktop, gnome-desktop{{end}}
d-i pkgsel/include string sudo curl{{if .P.Keep}} os-prober{{end}}
{{end}}d-i pkgsel/upgrade select full-upgrade
popularity-contest popularity-contest/participate boolean false
d-i grub-installer/only_debian boolean true
d-i grub-installer/with_other_os boolean {{if .P.Keep}}true{{else}}false{{end}}

d-i preseed/late_command string {{if .P.SSHKey}}in-target install -d -m 700 -o {{.P.Username}} -g {{.P.Username}} /home/{{.P.Username}}/.ssh; echo '{{.P.SSHKey}}' > /target/home/{{.P.Username}}/.ssh/authorized_keys; in-target chown {{.P.Username}}:{{.P.Username}} /home/{{.P.Username}}/.ssh/authorized_keys; in-target chmod 600 /home/{{.P.Username}}/.ssh/authorized_keys; {{end}}in-target usermod -aG sudo {{.P.Username}}; {{if eq .Spec.Distro "kali"}}in-target systemctl enable ssh NetworkManager; echo {{.P.Hostname}} > /target/etc/hostname; sed -i 's/^127\.0\.1\.1.*/127.0.1.1 {{.P.Hostname}}/' /target/etc/hosts; {{end}}{{if .P.Keep}}printf 'GRUB_DISABLE_OS_PROBER=false\nGRUB_TERMINAL=console\n' >> /target/etc/default/grub; in-target update-grub; {{end}}wget -q -O /dev/null {{.Boot}}/done || true
d-i finish-install/reboot_in_progress note
`, "platz.sh": keepScript, "wache.sh": guardScript},
	"ubuntu": {"user-data": `#cloud-config
autoinstall:
  version: 1
  locale: de_DE.UTF-8
  keyboard: {layout: de}
  timezone: Europe/Berlin
  identity:
    hostname: "{{.P.Hostname}}"
    username: "{{.P.Username}}"
    password: "{{.P.Hash}}"
  ssh:
    install-server: true
    allow-pw: {{if .P.SSHKey}}false{{else}}true{{end}}
{{- if .P.SSHKey}}
    authorized-keys:
      - "{{.P.SSHKey}}"
{{- end}}
{{- if .P.Keep}}
  early-commands:
    - "curl -fsS {{.Boot}}/platz.sh -o /tmp/platz.sh && bash /tmp/platz.sh"
{{- end}}
  storage:
    layout:
      name: direct
{{- if .P.Keep}}
      mode: use_gap
{{- else if .P.Disk}}
      match: {path: "{{.P.Disk}}"}
{{- end}}
{{- if .P.Desktop}}
  packages: [ubuntu-desktop-minimal]
{{- end}}
  updates: security
  late-commands:
{{- if .P.Keep}}
    - "curtin in-target -- sh -c 'apt-get install -y os-prober; echo GRUB_DISABLE_OS_PROBER=false >> /etc/default/grub; echo GRUB_TERMINAL=console >> /etc/default/grub; update-grub'"
{{- end}}
    - "wget -q -O /dev/null {{.Boot}}/done || curl -fsS {{.Boot}}/done || true"
  error-commands:
    - "wget -q -O /dev/null {{.Boot}}/failed || curl -fsS {{.Boot}}/failed || true"
`, "platz.sh": keepScript},
	"kickstart": {"ks.cfg": `text
lang de_DE.UTF-8
keyboard --vckeymap=de --xlayouts='de'
timezone Europe/Berlin --utc
{{.Spec.Source}}
network --bootproto=dhcp --hostname={{.P.Hostname}}
rootpw --lock
user --name={{.P.Username}} --groups=wheel --iscrypted --password={{.P.Hash}}
{{if .P.SSHKey}}sshkey --username={{.P.Username}} "{{.P.SSHKey}}"
{{end}}firstboot --disable
{{if eq .Spec.Distro "el"}}eula --agreed
{{end}}selinux --enforcing
firewall --enabled --ssh
services --enabled=sshd
%include /tmp/platte.ks
reboot

# Nur eine Festplatte verwenden. Ohne diese Angabe würde der Installer alle löschen.
%pre
{{if .P.Keep}}` + keepScript + `cat > /tmp/platte.ks <<KS
ignoredisk --only-use=$D
clearpart --none
bootloader --boot-drive=$D
autopart --type=plain --nohome
KS
{{else}}D="{{.P.Disk}}"
[ -n "$D" ] || D=$(lsblk -bdnpo NAME,TYPE,RM,RO,SIZE | awk '$2=="disk" && $3==0 && $4==0 && $5>8e9 && $1 !~ /zram|loop/ && !n++ {print $1}')
D=${D#/dev/}
cat > /tmp/platte.ks <<KS
ignoredisk --only-use=$D
zerombr
clearpart --all --initlabel --drives=$D
bootloader --boot-drive=$D
autopart --type=plain
KS
{{end}}%end

%packages
{{if .P.Desktop}}{{if eq .Spec.Distro "fedora"}}@^workstation-product-environment{{else}}@^graphical-server-environment{{end}}
{{end}}@core
openssh-server
sudo
curl
{{if .P.Keep}}os-prober
{{end}}%end

%post
{{if .P.Desktop}}systemctl set-default graphical.target
{{end}}{{if .P.Keep}}sed -i '/^GRUB_DISABLE_OS_PROBER/d;/^GRUB_TERMINAL/d' /etc/default/grub
echo 'GRUB_TERMINAL=console' >> /etc/default/grub
echo GRUB_DISABLE_OS_PROBER=false >> /etc/default/grub
grub2-editenv - unset menu_auto_hide
grub2-mkconfig -o /boot/grub2/grub.cfg
{{end}}curl -fsS --retry 5 {{.Boot}}/done || true
%end

%onerror
curl -fsS {{.Boot}}/failed || true
%end
`},
	"cachyos": {"cachyos.sh": cachyScript},
	"windows": {
		"winpeshl.ini": "[LaunchApps]\r\n\"install.bat\"\r\n",
		"install.bat": "@echo off\r\nwpeinit\r\necho PXE-KVM: Windows-Installation fuer {{.P.Hostname}}\r\n" +
			"set /a n=0\r\n:retry\r\nnet use Z: \"{{.Share}}\" /user:{{.SMBUser}} {{.SMBPass}} && goto ok\r\n" +
			"set /a n+=1\r\nif %n% geq 20 goto fail\r\nping -n 4 127.0.0.1 >nul\r\ngoto retry\r\n" +
			":ok\r\nZ:\\sources\\setup.exe /unattend:X:\\Windows\\System32\\unattend.xml\r\n" +
			"set rc=%errorlevel%\r\nif %rc%==0 goto end\r\n" +
			"echo Das Windows-Setup wurde beendet, Code %rc%. Die letzten Fehler:\r\n" +
			"for %%f in (X:\\$WINDOWS.~BT\\Sources\\Panther X:\\Windows\\Panther) do if exist %%f\\setuperr.log type %%f\\setuperr.log\r\ncmd\r\ngoto end\r\n" +
			":fail\r\necho Netzlaufwerk nicht erreichbar. Netzwerktreiber im Image vorhanden?\r\ncmd\r\n:end\r\n",
		"unattend.xml": `<?xml version="1.0" encoding="utf-8"?>
<unattend xmlns="urn:schemas-microsoft-com:unattend" xmlns:wcm="http://schemas.microsoft.com/WMIConfig/2002/State">
  <settings pass="windowsPE">
    <component name="Microsoft-Windows-International-Core-WinPE" processorArchitecture="amd64" publicKeyToken="31bf3856ad364e35" language="neutral" versionScope="nonSxS">
      <SetupUILanguage><UILanguage>{{.Lang}}</UILanguage></SetupUILanguage>
      <InputLocale>de-DE</InputLocale><SystemLocale>de-DE</SystemLocale><UILanguage>{{.Lang}}</UILanguage><UserLocale>de-DE</UserLocale>
    </component>
    <component name="Microsoft-Windows-Setup" processorArchitecture="amd64" publicKeyToken="31bf3856ad364e35" language="neutral" versionScope="nonSxS">
      <DiskConfiguration>
        <Disk wcm:action="add">
          <DiskID>{{if .P.Disk}}{{.P.Disk}}{{else}}0{{end}}</DiskID>
          <WillWipeDisk>true</WillWipeDisk>
          <CreatePartitions>
            <CreatePartition wcm:action="add"><Order>1</Order><Type>EFI</Type><Size>300</Size></CreatePartition>
            <CreatePartition wcm:action="add"><Order>2</Order><Type>MSR</Type><Size>16</Size></CreatePartition>
            <CreatePartition wcm:action="add"><Order>3</Order><Type>Primary</Type>{{if .P.WinGB}}<Size>{{.P.WinMB}}</Size>{{else}}<Extend>true</Extend>{{end}}</CreatePartition>
          </CreatePartitions>
          <ModifyPartitions>
            <ModifyPartition wcm:action="add"><Order>1</Order><PartitionID>1</PartitionID><Format>FAT32</Format><Label>System</Label></ModifyPartition>
            <ModifyPartition wcm:action="add"><Order>2</Order><PartitionID>3</PartitionID><Format>NTFS</Format><Label>Windows</Label><Letter>C</Letter></ModifyPartition>
          </ModifyPartitions>
        </Disk>
      </DiskConfiguration>
      <ImageInstall><OSImage>
        <InstallFrom><MetaData wcm:action="add"><Key>/IMAGE/INDEX</Key><Value>{{.P.Edition}}</Value></MetaData></InstallFrom>
        <InstallTo><DiskID>{{if .P.Disk}}{{.P.Disk}}{{else}}0{{end}}</DiskID><PartitionID>3</PartitionID></InstallTo>
      </OSImage></ImageInstall>
      <UserData><AcceptEula>true</AcceptEula>{{if .P.ProductKey}}<ProductKey><Key>{{.P.ProductKey}}</Key></ProductKey>{{end}}</UserData>
    </component>
  </settings>
  <settings pass="specialize">
    <component name="Microsoft-Windows-Shell-Setup" processorArchitecture="amd64" publicKeyToken="31bf3856ad364e35" language="neutral" versionScope="nonSxS">
      <ComputerName>{{.P.Hostname}}</ComputerName><TimeZone>W. Europe Standard Time</TimeZone>
    </component>
  </settings>
  <settings pass="oobeSystem">
    <component name="Microsoft-Windows-International-Core" processorArchitecture="amd64" publicKeyToken="31bf3856ad364e35" language="neutral" versionScope="nonSxS">
      <InputLocale>de-DE</InputLocale><SystemLocale>de-DE</SystemLocale><UILanguage>{{.Lang}}</UILanguage><UserLocale>de-DE</UserLocale>
    </component>
    <component name="Microsoft-Windows-Shell-Setup" processorArchitecture="amd64" publicKeyToken="31bf3856ad364e35" language="neutral" versionScope="nonSxS">
      <OOBE><HideEULAPage>true</HideEULAPage><HideOnlineAccountScreens>true</HideOnlineAccountScreens><HideWirelessSetupInOOBE>true</HideWirelessSetupInOOBE><ProtectYourPC>3</ProtectYourPC></OOBE>
      <UserAccounts>{{if .WinServer}}
        <AdministratorPassword><Value>{{xml .P.Password}}</Value><PlainText>true</PlainText></AdministratorPassword>{{end}}
        <LocalAccounts><LocalAccount wcm:action="add">
        <Name>{{xml .P.Username}}</Name><Group>Administrators</Group>
        <Password><Value>{{xml .P.Password}}</Value><PlainText>true</PlainText></Password>
      </LocalAccount></LocalAccounts></UserAccounts>
      <AutoLogon><Enabled>true</Enabled><LogonCount>1</LogonCount><Username>{{xml .P.Username}}</Username>
        <Password><Value>{{xml .P.Password}}</Value><PlainText>true</PlainText></Password></AutoLogon>
      <FirstLogonCommands><SynchronousCommand wcm:action="add"><Order>1</Order>
        <CommandLine>cmd /c curl.exe -fsS --retry 10 {{.Boot}}/done</CommandLine></SynchronousCommand></FirstLogonCommands>
    </component>
  </settings>
</unattend>
`},
}
