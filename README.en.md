# 📺 LadímTV

**A self-hosted IPTV manager, playlist editor, built-in EPG grabber and web player for Synology NAS.**

[🇨🇿 Čeština](README.md) | [🇬🇧 English](README.en.md)

![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)
![Synology](https://img.shields.io/badge/Synology-DSM%207-0086E5)
![Architecture](https://img.shields.io/badge/Architecture-geminilake-orange)
![IPTV](https://img.shields.io/badge/IPTV-M3U-green)
![EPG](https://img.shields.io/badge/EPG-XMLTV-green)
![FFmpeg](https://img.shields.io/badge/FFmpeg-QSV%20%7C%20VAAPI-007808?logo=ffmpeg)
![Languages](https://img.shields.io/badge/Languages-CS%20%7C%20EN%20%7C%20SK-blue)

## 📖 About the project

LadímTV is an application written in Go that brings IPTV playlist management, electronic program guides and live television together in a single, user-friendly web interface.

It runs as a native Synology DSM package without requiring Docker, Python or any additional runtime environment. It is primarily developed and used on the Synology DS220+.

## ✨ Key features

### 📋 IPTV management

- Import, edit and generate M3U/M3U8 playlists.
- Custom channel names, logos, groups, numbering and sorting.
- Bulk editing and preservation of custom settings during updates.
- Up to 10 backup streams per channel with automatic failover.
- Individual playback quality settings.

### 📅 EPG

- Support for multiple external XMLTV and XMLTV.GZ sources.
- Automatic and manual EPG mapping from external sources.
- Built-in EPG grabber from [tv.seznam.cz](https://tv.seznam.cz/).
- Dynamic catalog of more than 200 television channels.
- Configurable schedule coverage from 1 to 14 days, depending on provider availability.
- Manual assignment of built-in EPG independently of external sources.
- Local compressed cache and custom XMLTV output.
- Standalone TV guide for phones and desktops with channel search, what's on now and a day picker.

### ▶️ Web and TV player

- Live television playback using HLS.js and MPEGTS.js.
- Dedicated `/watch` television interface with remote control support.
- Interactive EPG timeline, favorite channels and groups.
- Browse past and upcoming programs within available EPG data.
- Audio track and subtitle selection, depending on stream and browser capabilities.
- Automatic playback recovery.

### 🚀 FFmpeg and hardware acceleration

Optional stream transcoding at the original resolution, up to 720p or up to 480p.

| Encoder | Processing | Advantage |
|---|---|---|
| Software (`libx264`) | CPU | Broad compatibility |
| Intel QSV (`h264_qsv`) | Intel GPU | Reduced CPU usage |
| VAAPI (`h264_vaapi`) | GPU | Linux hardware acceleration |

Includes automatic GPU detection, encoder diagnostics, an experimental low-latency mode and software fallback if hardware encoding fails before playback begins.

On transcoding interruptions, FFmpeg attempts HTTP reconnection when supported by the installed version. An interrupted primary stream with configured backups is retried once before switching to backups in order. A working backup is not interrupted within the same connection. For recognized HLS inputs, reconnection starts at the last segment when possible. Exact content synchronization between independent streams is not guaranteed.

QSV and VAAPI support is experimental and depends on hardware, drivers and the FFmpeg installation.

### ⚙️ Automation and system

- Automatic playlist and EPG updates.
- Hourly intervals or calendar-based scheduling.
- Next scheduled update information.
- Automatic configuration backups and restoration.
- Dedicated playback, encoder and EPG grabber logs.
- Password-protected administration and PIN-protected outputs.
- Optional HTTPS deployment.

The built-in scheduler operates independently of the web interface. No cron jobs or DSM Task Scheduler configuration are required.

### 🎨 User interface

- Czech, English and Slovak languages.
- Light, dark and system themes.
- Custom accent colors.
- Responsive design and contextual help.
- Local libraries without external CDN dependencies.

## 📸 Screenshots

![Player](screenshots/en_watch.png)
![Channels list](screenshots/en_channels.png)
![Channel edit](screenshots/en_channeledit.png)
![Dark mode](screenshots/en_darkmode.png)
![Sources](screenshots/en_sources.png)

## 🖥️ Compatibility

| Device / Application | Support |
|---|---|
| Synology DS220+ | Primary device |
| Synology DSM 7 | Native SPK package |
| TiviMate | M3U + XMLTV |
| VLC Media Player | M3U |
| Android TV / Smart TV | Compatible browser or IPTV player |
| Desktop and mobile devices | Web interface |

## 📦 Installation

### Requirements

- Synology NAS with `geminilake` architecture.
- DSM 7.0-41890 or newer.
- Your own working IPTV playlist.
- FFmpeg (optional).

### Installation steps

1. Download or build the `.spk` installation package.
2. Select **Manual Install** in DSM Package Center.
3. Install and start LadímTV.
4. Open the web interface on port `34410`.
5. Configure your password, IPTV playlist and EPG sources.

## 🔗 Output URLs

| Service | URL |
|---|---|
| Administration | `http://SERVER_IP:34410` |
| IPTV playlist | `http://SERVER_IP:34410/p/PIN` |
| XMLTV EPG | `http://SERVER_IP:34410/e/PIN` |
| TV guide in the browser | `http://SERVER_IP:34410/guide` |
| Television player | `http://SERVER_IP:34410/watch` |

Replace `SERVER_IP` with your server IP address and `PIN` with your configured access PIN.

Open the **TV guide** menu item or go to `/guide`. Signed-in administrators have immediate access. Other viewers use the playlist PIN. The guide shows active channels in playlist order and schedules from their assigned EPG sources.

## 🔐 Password change and recovery

Use **System → Account security** to change your password and generate a single-use recovery code. Store it safely and use **Forgot password?** on the sign-in screen if needed. Changing or resetting the password invalidates all admin sessions and any previous recovery code. The playlist PIN is unchanged. Email-based recovery is not available.

If you have no saved code, stop the package in DSM, connect via SSH and run as the package service account:

```bash
sudo -u ladimtv /var/packages/LadimTV/target/bin/ladimtv -data /var/packages/LadimTV/var/ladimtv -generate-recovery-code
```

Adjust the paths and account to match your installation if necessary. Only run this command while the service is stopped to avoid concurrent credential writes. The code is printed to the terminal. Restart the service and set a new password from the sign-in screen. Playlists, EPG and configuration are preserved. Use a trusted network or HTTPS for password recovery.

## 🛠️ Building from source

### Windows – PowerShell and WSL

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File ".\build-spk.ps1"
```

### Linux / WSL

```bash
sh synology/build-spk.sh --bootstrap-go
```

The resulting package is available in the `dist/` directory.


The project supports automated builds using GitHub Actions.

## 💻 Technologies

Go · HTML5 · CSS · JavaScript · HLS.js · MPEGTS.js · FFmpeg · Intel QSV · VAAPI · M3U · XMLTV · JSON · Synology DSM Package Framework

## ⚠️ Disclaimer

LadímTV does not provide television streams, IPTV subscriptions or access to paid services. Users must provide their own legally obtained IPTV sources.

The built-in EPG grabber uses an unofficial Seznam.cz API, whose availability and functionality may change.

This project is not officially affiliated with Synology, Seznam.cz, Intel or TiviMate.

The application is primarily designed for home network use. Do not publicly share credentials or IPTV source URLs.

## 🤝 Feedback

Feature suggestions, bug reports and improvement requests are welcome through GitHub Issues.

If you like this project, consider supporting it with a GitHub star ⭐.

---

**LadímTV – your television, your way.** 📺
