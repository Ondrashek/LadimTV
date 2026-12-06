# 📺 LadímTV

**Vlastní IPTV správce, editor playlistů, integrovaný EPG grabber a webový přehrávač pro Synology NAS.**

[🇨🇿 Čeština](README.md) | [🇬🇧 English](README.en.md)

![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)
![Synology](https://img.shields.io/badge/Synology-DSM%207-0086E5)
![Architecture](https://img.shields.io/badge/Architecture-geminilake-orange)
![IPTV](https://img.shields.io/badge/IPTV-M3U-green)
![EPG](https://img.shields.io/badge/EPG-XMLTV-green)
![FFmpeg](https://img.shields.io/badge/FFmpeg-QSV%20%7C%20VAAPI-007808?logo=ffmpeg)
![Languages](https://img.shields.io/badge/Languages-CS%20%7C%20EN%20%7C%20SK-blue)

## 📖 O projektu

LadímTV je aplikace napsaná v jazyce Go, která sjednocuje správu IPTV playlistů, televizních programů a živého vysílání do jednoho přehledného webového rozhraní.

Funguje jako nativní balíček pro Synology DSM bez nutnosti používat Docker, Python nebo další běhové prostředí. Primárně je vyvíjena a používána na Synology DS220+.

## ✨ Hlavní funkce

### 📋 Správa IPTV

- Import, editace a generování M3U/M3U8 playlistů.
- Vlastní názvy, loga, skupiny, číslování a řazení kanálů.
- Hromadné úpravy a zachování konfigurace při aktualizacích.
- Až 10 záložních streamů na kanál s automatickým přepínáním při výpadku.
- Individuální nastavení kvality přehrávání.

### 📅 EPG

- Podpora více externích XMLTV a XMLTV.GZ zdrojů.
- Automatické i ruční mapování EPG z externích zdrojů.
- Integrovaný EPG grabber z [tv.seznam.cz](https://tv.seznam.cz/).
- Dynamický katalog více než 200 televizních stanic.
- Nastavitelný rozsah programu od 1 do 14 dní podle dostupnosti poskytovatele.
- Ruční přiřazování integrovaného EPG nezávisle na externích zdrojích.
- Lokální komprimovaná cache a vlastní XMLTV výstup.
- Samostatný TV program pro mobil i počítač s vyhledáváním kanálů, přehledem vysílání a výběrem dne.

### ▶️ Webový a televizní přehrávač

- Živé vysílání přímo v prohlížeči pomocí HLS.js a MPEGTS.js.
- Samostatné televizní rozhraní `/watch` s podporou dálkového ovladače.
- Interaktivní časová osa EPG, oblíbené kanály a skupiny.
- Procházení minulých a budoucích pořadů v dostupném EPG.
- Výběr zvukových stop a titulků podle možností streamu a prohlížeče.
- Automatické obnovení přerušeného vysílání.

### 🚀 FFmpeg a hardwarová akcelerace

Volitelné překódování streamů v původním rozlišení, až 720p nebo až 480p.

| Enkodér | Zpracování | Výhoda |
|---|---|---|
| Software (`libx264`) | CPU | Široká kompatibilita |
| Intel QSV (`h264_qsv`) | Intel GPU | Nižší zatížení CPU |
| VAAPI (`h264_vaapi`) | GPU | Hardwarová akcelerace v Linuxu |

Součástí je automatická detekce GPU, diagnostika enkodérů, experimentální režim nižší latence a softwarový fallback při selhání hardwarového převodu před zahájením vysílání.

Při výpadku převodu se FFmpeg pokusí obnovit HTTP spojení (podle podpory instalované verze). Po přerušení již spuštěného hlavního streamu s nastavenými zálohami následuje jeden další pokus o hlavní zdroj, poté zálohy v daném pořadí. Funkční záloha se během stejného spojení nepřerušuje. U rozpoznaného HLS se opětovné připojení snaží začít u posledního segmentu. Přesná synchronizace obsahu nezávislých streamů není zaručena.

Podpora QSV a VAAPI je experimentální a závisí na hardwaru, ovladačích a instalaci FFmpeg.

### ⚙️ Automatizace a systém

- Automatická aktualizace playlistů a EPG.
- Hodinové intervaly nebo kalendářní plánování.
- Zobrazení příští plánované aktualizace.
- Automatické zálohování a obnova konfigurace.
- Samostatné logování přehrávání, enkodérů a EPG grabberu.
- Administrace chráněná heslem a výstupy zabezpečené PINem.
- Volitelný provoz přes HTTPS.

Integrovaný plánovač funguje nezávisle na webovém rozhraní. Není potřeba cron ani Plánovač úloh DSM.

### 🎨 Uživatelské rozhraní

- Čeština, angličtina a slovenština.
- Světlý, tmavý a systémový motiv.
- Volitelné akcentové barvy.
- Responzivní design a kontextová nápověda.
- Lokální knihovny bez závislosti na externím CDN.

## 📸 Screenshoty

![Player](screenshots/watch.png)
![Channels list](screenshots/channels.png)
![Channel edit](screenshots/channeledit.png)
![Dark mode](screenshots/darkmode.png)
![Sources](screenshots/sources.png)

## 🖥️ Kompatibilita

| Zařízení / aplikace | Podpora |
|---|---|
| Synology DS220+ | Primární zařízení |
| Synology DSM 7 | Nativní SPK balíček |
| TiviMate | M3U + XMLTV |
| VLC Media Player | M3U |
| Android TV / Smart TV | Kompatibilní prohlížeč nebo IPTV přehrávač |
| PC a mobilní zařízení | Webové rozhraní |

## 📦 Instalace

### Požadavky

- Synology NAS s architekturou `geminilake`.
- DSM 7.0-41890 nebo novější.
- Vlastní funkční IPTV playlist.
- FFmpeg (volitelně).

### Postup

1. Stáhněte nebo sestavte instalační balíček `.spk`.
2. V Centru balíčků DSM vyberte **Ruční instalace**.
3. Nainstalujte a spusťte LadímTV.
4. Otevřete webové rozhraní na portu `34410`.
5. Nastavte heslo, IPTV playlist a EPG zdroje.

## 🔗 Výstupní adresy

| Služba | URL |
|---|---|
| Administrace | `http://IP_SERVER:34410` |
| IPTV playlist | `http://IP_SERVER:34410/p/PIN` |
| XMLTV EPG | `http://IP_SERVER:34410/e/PIN` |
| TV program v prohlížeči | `http://IP_SERVER:34410/guide` |
| Televizní přehrávač | `http://IP_SERVER:34410/watch` |

Nahraďte `IP_SERVER` adresou svého serveru a `PIN` nastaveným přístupovým PINem.

TV program otevřete z menu **TV program** nebo přes `/guide`. Přihlášení správci mají přístup rovnou. Ostatní použijí PIN playlistu. Stránka ukazuje aktivní kanály v pořadí playlistu a program z přiřazených zdrojů EPG.

## 🔐 Změna a obnova hesla

V sekci **Systém → Zabezpečení účtu** lze změnit heslo a vytvořit jednorázový obnovovací kód. Kód si bezpečně uložte. Na přihlašovací obrazovce jej použijete přes **Zapomenuté heslo?**. Změna či obnova hesla zneplatní všechny administrátorské relace a předchozí obnovovací kód. PIN playlistu se nemění. Aplikace nepoužívá e-mailovou obnovu.

Pokud jste kód neuložili, zastavte balíček v DSM, přihlaste se přes SSH a jako účet služby spusťte:

```bash
sudo -u ladimtv /var/packages/LadimTV/target/bin/ladimtv -data /var/packages/LadimTV/var/ladimtv -generate-recovery-code
```

Cesty a účet případně upravte podle skutečné instalace. Příkaz spouštějte pouze při zastavené službě, aby nedošlo ke konfliktu se zápisem přihlašovacích údajů. Kód se vypíše do terminálu. Poté službu spusťte a nastavte nové heslo na přihlašovací obrazovce. Playlisty, EPG a nastavení zůstanou zachovány. Pro obnovu hesla používejte důvěryhodnou síť nebo HTTPS.

## 🛠️ Sestavení ze zdrojového kódu

### Windows – PowerShell a WSL

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File ".\build-spk.ps1"
```

### Linux / WSL

```bash
sh synology/build-spk.sh --bootstrap-go
```

Výsledný balíček se nachází v adresáři `dist/`.


Projekt podporuje automatizované sestavování pomocí GitHub Actions.

## 💻 Použité technologie

Go · HTML5 · CSS · JavaScript · HLS.js · MPEGTS.js · FFmpeg · Intel QSV · VAAPI · M3U · XMLTV · JSON · Synology DSM Package Framework

## ⚠️ Upozornění

LadímTV neposkytuje televizní streamy, IPTV předplatné ani přístup k placeným službám. Uživatel musí disponovat vlastními legálně získanými zdroji.

Integrovaný EPG grabber využívá neoficiální rozhraní Seznam.cz, jehož dostupnost a funkčnost se mohou změnit.

Projekt není oficiálně spojen se společnostmi Synology, Seznam.cz, Intel ani TiviMate.

Aplikace je primárně určena pro domácí síť. Přístupové údaje a adresy IPTV zdrojů nesdílejte veřejně.

## 🤝 Zpětná vazba

Návrhy na vylepšení a hlášení chyb jsou vítány prostřednictvím GitHub Issues.

Pokud se vám projekt líbí, můžete jej podpořit hvězdičkou ⭐.

---

**LadímTV – nalaďte si televizi podle sebe.** 📺
