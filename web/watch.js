'use strict';

const watchVideo = byId('video');
const watchList = byId('watch-channels');
const watchScreen = byId('watch-screen');
const playerPanels = {
  guide: byId('watch-list-panel'),
  info: byId('watch-info-panel'),
  controls: byId('watch-controls-panel'),
};
let watchChannels = [];
let tunedChannel;
let watchAttempt;
let tuneVersion = 0;
let guideAbort;
let programmeData = [];
let retryTimer;
let releasePlayback = Promise.resolve();
let digits = '';
let digitTimer;
let controlsTimer;
let playerMenu = 'none';
let remoteMenuNavigation = false;
let currentProgramme, nextProgramme;
let watchTranscoding = false;
let preferWatchTranscoding = false;
const showTime = new Intl.DateTimeFormat(uiLocale, {hour: 'numeric', minute: '2-digit'});

function readPreference(key, fallback) {
  try { return JSON.parse(localStorage.getItem(key)) ?? fallback; }
  catch { return fallback; }
}

function savePreference(key, value) {
  try { localStorage.setItem(key, JSON.stringify(value)); }
  catch { /* Playback works in browsers with disabled storage. */ }
}

const savedFavourites = readPreference('ladimtv-favourites', []);
const favourites = new Set(Array.isArray(savedFavourites) ? savedFavourites : []);
let lastChannel = readPreference('ladimtv-last-channel', '');
const watchShortcuts = {
  channels: {label: tr("Přehled kanálů"), keys: ['c', 'ArrowLeft'], run: () => showPlayerMenu('guide')},
  guide: {label: tr("TV program"), keys: ['g', 'Guide', 'TVGuide', 'ArrowRight'], run: () => showPlayerMenu('guide')},
  info: {label: tr("Informace o pořadu"), keys: ['i', 'Info'], run: () => showProgrammeInfo(currentProgramme || nextProgramme)},
  previous: {label: tr("Předchozí kanál"), keys: ['ChannelDown', 'PageUp', 'ArrowUp'], run: () => changeWatchChannel(-1)},
  next: {label: tr("Další kanál"), keys: ['ChannelUp', 'PageDown', 'ArrowDown'], run: () => changeWatchChannel(1)},
  playback: {label: tr("Přehrát / pozastavit"), keys: ['MediaPlayPause'], run: toggleWatchPlayback},
};
const shortcutDialog = byId('watch-shortcut-dialog');
const languageDialog = byId('watch-language-dialog');
const savedShortcuts = readPreference('ladimtv-watch-shortcuts', {});
let customShortcuts = Object.fromEntries(Object.keys(watchShortcuts)
  .filter((action) => typeof savedShortcuts[action] === 'string').map((action) => [action, savedShortcuts[action]]));
let shortcutCapture;

function watchKey(event) {
  const aliases={Up:'ArrowUp',Down:'ArrowDown',Left:'ArrowLeft',Right:'ArrowRight',Esc:'Escape',OK:'Enter',BrowserBack:'GoBack'};
  if(aliases[event.key])return aliases[event.key];
  if (event.key && event.key !== 'Unidentified') return event.key.length === 1 ? event.key.toLowerCase() : event.key;
  const codes={13:'Enter',27:'Escape',37:'ArrowLeft',38:'ArrowUp',39:'ArrowRight',40:'ArrowDown',461:'GoBack',10009:'GoBack'};
  if(codes[event.keyCode||event.which])return codes[event.keyCode||event.which];
  if (event.keyCode) return `keyCode:${event.keyCode}`;
  return '';
}

function shortcutLabel(key) {
  return {ArrowLeft: '←', ArrowRight: '→', ArrowUp: '↑', ArrowDown: '↓', ' ': tr("Mezerník"), MediaPlayPause: tr("Přehrát / pauza")}[key]
    || (key.startsWith('keyCode:') ? tr("Tlačítko {0}", key.slice(8)) : key.length === 1 ? key.toUpperCase() : key);
}

function renderShortcuts(focus) {
  const list = byId('shortcut-list');
  list.replaceChildren();
  for (const [action, {label, keys}] of Object.entries(watchShortcuts)) {
    const row = element('div', '', 'shortcut-row');
    const binding = customShortcuts[action];
    const text = binding ? shortcutLabel(binding) : keys.slice(0, 2).map(shortcutLabel).join(' / ');
    const button = element('button', text);
    button.type = 'button';
    button.setAttribute('aria-label', tr("{0} · {1} · Změnit tlačítko", label, text));
    button.onclick = () => {
      shortcutCapture = action;
      byId('shortcut-status').textContent = tr("Stiskněte nové tlačítko pro „{0}“.", label);
    };
    row.append(element('span', label), button);
    list.append(row);
    if (action === focus) button.focus();
  }
}

function captureWatchKey(event) {
  if (!shortcutCapture) return;
  if (event.repeat) { event.preventDefault(); return; }
  const key = watchKey(event);
  if (key === 'Escape') {
    event.preventDefault();
    shortcutCapture = undefined;
    byId('shortcut-status').textContent = '';
    return;
  }
  if (!key || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey || /^[0-9]$/.test(key) ||
      ['Backspace', 'GoBack', 'Enter', 'Select', 'Tab', 'Shift', 'Control', 'Alt', 'Meta', 'Dead'].includes(key)) {
    byId('shortcut-status').textContent = tr("Toto tlačítko slouží k navigaci nebo zadávání čísel. Zkuste jiné.");
    if (key !== 'Tab') event.preventDefault();
    return;
  }
  event.preventDefault();
  if (Object.entries(customShortcuts).some(([action, value]) => action !== shortcutCapture && value === key)) {
    byId('shortcut-status').textContent = tr("Toto tlačítko už je přiřazené jiné funkci.");
    return;
  }
  customShortcuts[shortcutCapture] = key;
  savePreference('ladimtv-watch-shortcuts', customShortcuts);
  renderShortcuts(shortcutCapture);
  shortcutCapture = undefined;
  byId('shortcut-status').textContent = tr("Tlačítko je uložené.");
}

function scheduleControlsHide() {
  clearTimeout(controlsTimer);
  if (playerMenu === 'controls' && !remoteMenuNavigation && !shortcutDialog.open && !languageDialog.open && !document.activeElement?.matches('select') && watchAttempt?.playing && !watchVideo.paused) {
    controlsTimer = setTimeout(() => showPlayerMenu('none'), 5000);
  }
}

function showPlayerMenu(menu, moveFocus = true) {
  clearTimeout(controlsTimer);
  if(menu !== playerMenu) remoteMenuNavigation=false;
  playerMenu = menu;
  watchScreen.dataset.menu = menu;
  for (const [name, panel] of Object.entries(playerPanels)) panel.hidden = name !== menu;
  byId('watch-guide-details').hidden = menu !== 'guide';
  if (menu === 'guide') {
    selectTimelineProgramme(timelineChannel || tunedChannel);
    scheduleTimelineLoad();
  } else {
    timelinePendingFocus=undefined;
    timelineRequest?.abort();
    timelineRequest=undefined;
  }
  if (moveFocus) {
    const preferred = {
      guide: watchList.querySelector('[aria-pressed="true"]')
        || watchList.querySelector(`[data-watch-channel="${watchChannels.find((ch) => ch.id === lastChannel)?.id || ''}"]`)
        || watchList.querySelector('.watch-channel'),
      controls: byId('watch-panel-channels'),
    };
    (preferred[menu] || playerPanels[menu]?.querySelector('button') || watchScreen).focus();
  }
  scheduleControlsHide();
}

function timeRange(show) {
  return showTime.format(show.from) + (hasDate(show.stop) ? `–${showTime.format(show.to)}` : '');
}

function showProgrammeInfo(show) {
  byId('watch-info-title').textContent = show?.title || tr("Informace o pořadu");
  const meta = byId('watch-info-meta');
  meta.hidden = !show;
  meta.textContent = show ? [tunedChannel?.name, timeRange(show), show.category].filter(Boolean).join(' · ') : '';
  byId('watch-info-description').textContent = show?.description || (show ? tr("Tento pořad v XMLTV nemá popis.") : tr("Pro tento kanál není dostupný pořad."));
  showPlayerMenu('info');
}

function visibleWatchChannels() {
  const query = normalize(byId('watch-search').value.trim());
  const group = byId('watch-group').value;
  const onlyFavourites = byId('watch-favourites').getAttribute('aria-pressed') === 'true';
  return watchChannels.filter((ch) => (!group || ch.group === group)
    && (!onlyFavourites || favourites.has(ch.id))
    && (!query || normalize(ch.name).includes(query) || normalize(ch.originalName || '').includes(query) || String(ch.number).includes(query)));
}

function renderWatchList() {
  const focused = document.activeElement?.dataset.watchChannel;
  const scrollTop = timelineViewport.scrollTop;
  const items = document.createDocumentFragment();
  const matches = visibleWatchChannels();
  timelinePendingFocus=undefined;
  timelineRows.clear();
  for (const channel of matches) {
    const button = element('button', '', 'watch-channel');
    button.type = 'button';
    button.dataset.watchChannel = channel.id;
    button.setAttribute('aria-pressed', String(tunedChannel?.id === channel.id));
    button.append(element('span', channel.number, 'watch-number'), channelLogo(channel), channelNames(channel));
    if (favourites.has(channel.id)) {
      const star = element('span', '★', 'watch-star-icon');
      star.setAttribute('aria-label', tr("Oblíbený"));
      button.append(star);
    }
    button.onfocus = () => selectTimelineProgramme(channel);
    button.onclick = () => playChannel(channel);
    const row = element('div', '', 'timeline-row');
    const station = element('div', '', 'timeline-station');
    const track = element('div', '', 'timeline-track');
    timelineRows.set(channel.id, track);
    renderTimelineTrack(channel.id, track);
    station.append(button);
    row.append(station, track);
    items.append(row);
  }
  if (!matches.length) items.append(element('p', tr("Žádné dostupné kanály."), 'muted'));
  watchList.replaceChildren(items);
  timelineViewport.scrollTop = scrollTop;
  if (focused) watchList.querySelector(`[data-watch-channel="${focused}"]`)?.focus({preventScroll: true});
  updateWatchControls(matches.length);
  scheduleTimelineLoad();
}

function openWatch() {
  if (!standaloneWatch) {
    watchChannels = channels.filter((ch) => !ch.edit.hidden && ch.kind);
    watchTranscoding = state.transcoding;
    preferWatchTranscoding = state.settings.webTranscode;
  }
  const groups = [...new Set(watchChannels.map((ch) => ch.group).filter(Boolean))].sort((a, b) => a.localeCompare(b, uiLocale));
  const select = byId('watch-group');
  const prior = select.value;
  select.replaceChildren(option('', tr("Všechny skupiny")));
  for (const group of groups) select.add(option(group, group));
  if (groups.includes(prior)) select.value = prior;
  timelineChannel = undefined;
  resetTimeline();
  renderWatchList();
  const last = standaloneWatch && watchChannels.find((channel) => channel.id === lastChannel);
  showPlayerMenu('guide');
  if (last) playChannel(last);
}

function setWatchStopVisible(visible) {
  byId('stop-watch').hidden = !visible;
  byId('guide-stop').hidden = !visible;
}

function updateWatchControls(count) {
  byId('watch-previous').disabled = count === 0;
  byId('watch-next').disabled = count === 0;
  byId('watch-fullscreen').disabled = !watchScreen.requestFullscreen;
  const star = byId('watch-star');
  star.hidden = !tunedChannel;
  const isFavourite = Boolean(tunedChannel && favourites.has(tunedChannel.id));
  star.setAttribute('aria-pressed', String(isFavourite));
  star.textContent = isFavourite ? tr("Odebrat z oblíbených") : tr("Přidat k oblíbeným");
}

function showWatchStatus(message = '', retry = false) {
  const label = byId('watch-status');
  label.hidden = !message;
  label.textContent = message;
  byId('watch-retry').hidden = !retry;
  if (retry && activeView === 'watch' && playerMenu === 'none') showPlayerMenu('controls');
}

function updateMediaControls() {
  const play = byId('watch-play');
  play.disabled = !tunedChannel;
  setWatchIcon(play,watchAttempt && !watchAttempt.blocked ? '⏸' : '▶',watchAttempt && !watchAttempt.blocked ? tr("Pauza") : tr("Přehrát"));
  const mute = byId('watch-mute');
  setWatchIcon(mute,watchVideo.muted?'🔇':'🔊',watchVideo.muted ? tr("Zapnout zvuk") : tr("Ztišit"));
  mute.setAttribute('aria-pressed', String(watchVideo.muted));
  updateWatchTracks();
  scheduleControlsHide();
}

function toggleWatchPlayback() {
  if (watchAttempt?.blocked) {
    watchVideo.play().catch(() => showWatchStatus(tr("Přehrávání se nepodařilo spustit.")));
  } else if (watchAttempt || !byId('stop-watch').hidden) {
    stopWatching(tr("Přehrávání pozastavené."));
  } else if (tunedChannel) {
    playChannel(tunedChannel);
  }
}

function detachPlayback() {
  const attempt = watchAttempt;
  if (!attempt) return releasePlayback;
  watchAttempt = undefined;
  clearInterval(attempt.monitor);
  watchVideo.onplaying = null;
  watchVideo.onerror = null;
  watchVideo.onended = null;
  unloadMedia(watchVideo, attempt);
  updateMediaControls();
  releasePlayback = releaseMedia(attempt.key);
  return releasePlayback;
}

async function stopWatching(message = tr("Přehrávání zastavené.")) {
  tuneVersion++;
  if (shortcutDialog.open) shortcutDialog.close();
  if (languageDialog.open) languageDialog.close();
  clearTimeout(retryTimer);
  clearTimeout(digitTimer);
  clearTimeout(controlsTimer);
  digits = '';
  byId('watch-tune').hidden = true;
  guideAbort?.abort();
  setWatchStopVisible(false);
  if (tunedChannel) showWatchStatus(message, true);
  await detachPlayback();
}

async function playChannel(channel) {
  const version = ++tuneVersion;
  clearTimeout(retryTimer);
  const release = detachPlayback();
  tunedChannel = channel;
  lastChannel = channel.id;
  savePreference('ladimtv-last-channel', lastChannel);
  for (const button of watchList.querySelectorAll('[data-watch-channel]')) {
    button.setAttribute('aria-pressed', String(button.dataset.watchChannel === channel.id));
  }
  updateWatchControls(visibleWatchChannels().length);
  if (playerMenu === 'guide') selectTimelineProgramme(channel);
  else showPlayerMenu('none');
  byId('watch-title').textContent = `${channel.number} · ${channel.name}`;
  const original = byId('watch-original');
  original.hidden = !channel.originalName || channel.originalName === channel.name;
  original.textContent = channel.originalName || '';
  const logo = byId('watch-logo');
  logo.replaceChildren(channelLogo(channel));
  logo.hidden = false;
  setWatchStopVisible(true);
  showWatchStatus(tr("Načítám vysílání…"));
  loadProgrammes(channel, version);
  await release;
  if (version === tuneVersion && activeView === 'watch') startPlayback(channel, version, 0);
}

function startPlayback(channel, version, retryCount, formatIndex = 0) {
  const formats = mediaFormats(watchVideo, channel.kind, watchTranscoding, (channel.quality || channel.edit?.quality) ? (channel.quality || channel.edit?.quality) !== "original" : preferWatchTranscoding);
  const format = formats[formatIndex];
  if (!format) {
    setWatchStopVisible(false);
    showWatchStatus(tr("Prohlížeč nepodporuje formát tohoto streamu."), true);
    reportMediaError(mediaKey(), channel, channel.kind, 'format');
    return;
  }
  const attempt = {key: mediaKey(), playing: false, blocked: false};
  const stallTimeout = format === 'compat' ? ffmpegPlaybackTimeout : 15_000;
  watchAttempt = attempt;
  updateMediaControls();
  const source = `/stream/${channel.id}?web=${attempt.key}${format === 'compat' ? '&compat=1' : ''}`;
  let lastTime = 0, lastProgress = Date.now();

  const failed = async (status, reason = 'player', nextFormat = formatIndex + 1) => {
    if (watchAttempt !== attempt || version !== tuneVersion) return;
    reportMediaError(attempt.key, channel, format, reason, status);
    const limit = Number(status) === 429;
    const elapsed = Date.now() - (attempt.playingSince || Date.now());
    const count = elapsed >= 30_000 ? 0 : retryCount;
    const canRetry = !limit && count < 3;
    const tryOtherFormat = canRetry && nextFormat < formats.length;
    await detachPlayback();
    if (version !== tuneVersion || activeView !== 'watch') return;
    if (canRetry) {
      const switching = format === 'compat' ? tr("Zkouším tento kanál bez FFmpeg…") : tr("Zkouším jiný formát streamu…");
      showWatchStatus(tryOtherFormat ? switching : tr("Obnovuji připojení · pokus {0} ze 3…", count + 1));
      retryTimer = setTimeout(() => {
        if (version === tuneVersion && activeView === 'watch') startPlayback(channel, version, count + 1, tryOtherFormat ? nextFormat : formatIndex);
      }, tryOtherFormat ? 100 : 750 * 2 ** count);
    } else {
      setWatchStopVisible(false);
      showWatchStatus(limit ? tr("Limit souběžných přehrávání je vyčerpaný.") : tr("Vysílání se nepodařilo obnovit."), true);
    }
  };

  const autoplay = async () => {
    try {
      await watchVideo.play();
    } catch (error) {
      if (watchAttempt !== attempt || error.name === 'AbortError') return;
      if (error.name !== 'NotAllowedError') { failed(); return; }
      if (!watchVideo.muted) {
        watchVideo.muted = true;
        try {
          await watchVideo.play();
          if (watchAttempt === attempt && playerMenu === 'none') showPlayerMenu('controls');
          return;
        }
        catch (mutedError) {
          if (watchAttempt !== attempt || mutedError.name === 'AbortError') return;
          if (mutedError.name !== 'NotAllowedError') { failed(); return; }
        }
      }
      attempt.blocked = true;
      updateMediaControls();
      showWatchStatus(tr("Spusťte přehrávání tlačítkem Přehrát."));
      showPlayerMenu('controls');
      byId('watch-play').focus();
    }
  };

  watchVideo.onplaying = () => {
    attempt.blocked = false;
    attempt.playing = true;
    attempt.playingSince ??= Date.now();
    lastProgress = Date.now();
    showWatchStatus();
    updateMediaControls();
  };
  watchVideo.onerror = () => failed(undefined, mediaErrorReason(watchVideo));
  watchVideo.onended = () => failed(undefined, 'ended');
  attempt.monitor = setInterval(() => {
    if (watchAttempt !== attempt || attempt.blocked || document.hidden) return;
    const now = Date.now();
    if (!attempt.playing && now - lastProgress > startupTimeout(channel,format)) {
      failed(undefined, 'startup');
    } else if (attempt.playing && !channel.audioOnly && !watchVideo.videoWidth && now - attempt.playingSince > 4000) {
      const compatible = formats.indexOf('compat');
      if (formatIndex + 1 < formats.length && retryCount < 3) failed(undefined, 'video', compatible > formatIndex ? compatible : formatIndex + 1);
      else {
        if (watchVideo.currentTime !== lastTime) { lastTime = watchVideo.currentTime; lastProgress = now; }
        if (now - lastProgress > stallTimeout) failed(undefined, 'stalled');
        else {
          showWatchStatus(tr("Dostupný je pouze zvuk."));
          if (!attempt.videoWarning) {
            attempt.videoWarning = true;
            reportMediaError(attempt.key, channel, format, 'video');
          }
        }
      }
    } else if (watchVideo.currentTime !== lastTime) {
      lastTime = watchVideo.currentTime;
      lastProgress = now;
      if (watchVideo.videoWidth && byId('watch-status').textContent === tr("Dostupný je pouze zvuk.")) showWatchStatus();
    } else if (now - lastProgress > stallTimeout) failed(undefined, 'stalled');
  }, 1000);

  try {
    attachMediaSource(watchVideo, source, format === 'compat' ? 'mpegts' : format, attempt, autoplay, failed, true);
    if (window.Hls && attempt.engine instanceof window.Hls) for (const event of [Hls.Events.AUDIO_TRACKS_UPDATED,Hls.Events.SUBTITLE_TRACKS_UPDATED,Hls.Events.AUDIO_TRACK_SWITCHED,Hls.Events.SUBTITLE_TRACK_SWITCH]) if(event)attempt.engine.on(event,updateWatchTracks);
  } catch {
    failed();
  }
}

async function loadProgrammes(channel, version) {
  guideAbort?.abort();
  guideAbort = new AbortController();
  programmeData = [];
  currentProgramme = nextProgramme = undefined;
  byId('watch-now').hidden = true;
  try {
    const data = await api(`programmes/${channel.id}`, 'GET', undefined, guideAbort.signal);
    if (version !== tuneVersion) return;
    programmeData = data;
    renderProgrammes();
  } catch { /* The programme grid loads its own time window. */ }
}

const parseProgramme = (show) => ({...show, from: new Date(show.start), to: new Date(show.stop)});

function renderProgrammes() {
  const now = Date.now();
  const parsed = programmeData.map(parseProgramme);
  const current = parsed.find((show) => show.from <= now && (show.to > now || !hasDate(show.stop)));
  const next = parsed.find((show) => show.from > now);
  currentProgramme = current;
  nextProgramme = next;
  byId('watch-now').hidden = !current;
  if (current) {
    byId('programme-now').textContent = current.title;
    const progress = byId('programme-progress');
    progress.hidden = !hasDate(current.stop);
    if (!progress.hidden) progress.value = 100 * (now - current.from) / (current.to - current.from);
    byId('watch-next-show').hidden = !next;
    byId('programme-next').textContent = next?.title || '';
  }
}

function changeWatchChannel(delta) {
  const list = visibleWatchChannels();
  if (!list.length) return;
  const index = list.findIndex((ch) => ch.id === tunedChannel?.id);
  const next = index < 0 ? (delta > 0 ? 0 : list.length - 1) : (index + delta + list.length) % list.length;
  playChannel(list[next]);
}

function finishNumericTune() {
  const number = Number(digits);
  digits = '';
  clearTimeout(digitTimer);
  byId('watch-tune').hidden = true;
  const channel = watchChannels.find((ch) => ch.number === number);
  if (channel) {
    if (!visibleWatchChannels().some((ch) => ch.id === channel.id)) {
      byId('watch-search').value = '';
      byId('watch-group').value = '';
      byId('watch-favourites').setAttribute('aria-pressed', 'false');
    }
    playChannel(channel);
  } else {
    showWatchStatus(tr("Kanál s číslem {0} není v playlistu.", number));
  }
}

// Navigation inside a visible menu always takes precedence over channel shortcuts.
function watchDirection(key, menuOpen) {
  if(menuOpen) key=({ChannelDown:'ArrowUp',PageUp:'ArrowUp',ChannelUp:'ArrowDown',PageDown:'ArrowDown'})[key]||key;
  return {ArrowUp:[0,-1],ArrowDown:[0,1],ArrowLeft:[-1,0],ArrowRight:[1,0]}[key];
}
function moveWatchFocus(panel,current,dx,dy) {
  const candidates=[...panel.querySelectorAll('button, a[href], input, select')].filter(el=>!el.disabled&&el.getClientRects().length);
  if(!panel.contains(current)) {candidates[0]?.focus();return;}
  const origin=current.getBoundingClientRect(),listBounds=timelineViewport.getBoundingClientRect();
  let best,score=Infinity;
  for(const candidate of candidates) {
    if(candidate===current)continue;
    const box=candidate.getBoundingClientRect();
    if(watchList.contains(candidate)&&(box.bottom<=listBounds.top||box.top>=listBounds.bottom))continue;
    const x=(box.left+box.right-origin.left-origin.right)/2,y=(box.top+box.bottom-origin.top-origin.bottom)/2;
    const forward=x*dx+y*dy;if(forward<=4)continue;
    const across=Math.abs(y*dx+x*dy),distance=forward+2.5*across;
    if(distance<score){score=distance;best=candidate;}
  }
  best?.focus();
}
function navigateWatch(event) {
  if (activeView !== 'watch' || event.defaultPrevented) return;
  if (event.altKey || event.ctrlKey || event.metaKey) return;
  const current=document.activeElement, key=watchKey(event);
  if(languageDialog.open) {
    const buttons=[...languageDialog.querySelectorAll('button:enabled')];
    const index=buttons.indexOf(current);
    const direction=watchDirection(key,true);
    if(direction || key==='Tab') {
      event.preventDefault();
      const step=key==='Tab'?(event.shiftKey?-1:1):(direction[1]||0);
      buttons[index<0?0:Math.max(0,Math.min(buttons.length-1,index+step))]?.focus();
    } else if(['Enter','Select'].includes(key)) {
      event.preventDefault();if(!event.repeat && index>=0)current.click();
    } else if(['Escape','GoBack','Backspace'].includes(key)) {
      event.preventDefault();languageDialog.close();
    } else event.preventDefault();
    return;
  }
  if(shortcutDialog.open) {
    if(shortcutCapture){captureWatchKey(event);return;}
    const direction=watchDirection(key,true);
    if(direction){event.preventDefault();moveWatchFocus(shortcutDialog,current,...direction);}
    else if(['Enter','Select'].includes(key)&&current?.matches('button:enabled')){event.preventDefault();if(!event.repeat)current.click();}
    else if(['Escape','GoBack','Backspace'].includes(key)){event.preventDefault();shortcutDialog.close();}
    return;
  }
  const panel=playerPanels[playerMenu];
  const direction=watchDirection(key,Boolean(panel));
  if (key === 'Escape' || key === 'GoBack' || (key === 'Backspace' && !current?.matches('input, textarea'))) {
    event.preventDefault();
    if (playerMenu === 'info' && !byId('watch-info-back').hidden) showPlayerMenu('guide');
    else if (playerMenu !== 'none') showPlayerMenu('none');
    else if (!standaloneWatch) exitWatch();
    else showPlayerMenu('controls');
    return;
  }
  if(panel && direction) {
    remoteMenuNavigation=true;clearTimeout(controlsTimer);
    const [dx,dy]=direction;
    // Native select/date inputs own their keys. Range controls use left/right
    // for adjustment and up/down to leave the slider, not to change stations.
    if(panel.contains(current)) {
      if(current.matches('select,input[type=date]'))return;
      if(current.matches('input[type=range]') && dx)return;
      if(current.matches('input:not([type=range]),textarea') && dx)return;
    }
    event.preventDefault();
    if(playerMenu==='guide' && navigateTimeline(current,dx,dy))return;
    if(!panel.contains(current)){showPlayerMenu(playerMenu);return;}
    moveWatchFocus(panel,current,dx,dy);return;
  }
  if(panel?.contains(current)&&current?.matches('input,textarea,select'))return;
  if (/^[0-9]$/.test(key)) {
    event.preventDefault();
    digits = (digits + key).slice(-6);
    const indicator = byId('watch-tune');
    indicator.textContent = digits;
    indicator.hidden = false;
    clearTimeout(digitTimer);
    digitTimer = setTimeout(finishNumericTune, 1200);
    return;
  }
  if (key === 'Enter' && digits !== '') {
    event.preventDefault();finishNumericTune();return;
  }
  if (key === 'Enter' || key === 'Select') {
    event.preventDefault();
    if (!event.repeat) {
      if (panel?.contains(current) && current?.matches('button:enabled, a[href]')) current.click();
      else showPlayerMenu('controls');
    }
    return;
  }
  scheduleControlsHide();
  const custom = Object.keys(watchShortcuts).find(action=>customShortcuts[action]===key || (event.keyCode && customShortcuts[action]===`keyCode:${event.keyCode}`));
  const shortcut=custom || Object.keys(watchShortcuts).find(action=>!customShortcuts[action]&&watchShortcuts[action].keys.includes(key));
  if(shortcut){event.preventDefault();if(!event.repeat)watchShortcuts[shortcut].run();return;}
  if(direction)event.preventDefault();
}

function showWatchAuth() {
  stopWatching();
  activeView = null;
  document.body.classList.remove('player-open');
  byId('watch-view').hidden = true;
  byId('watch-logout').hidden = true;
  byId('watch-auth').hidden = false;
  byId('watch-pin').value = '';
  byId('watch-pin').focus();
}

async function startWatchMode() {
  const session = await api('watch/session');
  if (!session.authenticated) {
    showWatchAuth();
    return;
  }
  watchChannels = await api('watch/channels');
  watchTranscoding = session.transcoding;
  preferWatchTranscoding = session.webTranscode;
  byId('watch-auth').hidden = true;
  byId('watch-view').hidden = false;
  byId('watch-logout').hidden = session.admin;
  activeView = 'watch';
  document.body.classList.add('player-open');
  openWatch();
}

function exitWatch() {
  if (document.fullscreenElement === watchScreen) document.exitFullscreen?.().catch(() => {});
  showPlayerMenu('none', false);
  showView('channels');
}

byId('watch-search').oninput = renderWatchList;
byId('watch-group').onchange = renderWatchList;
byId('watch-favourites').onclick = (event) => {
  event.target.setAttribute('aria-pressed', String(event.target.getAttribute('aria-pressed') !== 'true'));
  renderWatchList();
};
byId('watch-star').onclick = () => {
  if (!tunedChannel) return;
  if (favourites.has(tunedChannel.id)) favourites.delete(tunedChannel.id);
  else favourites.add(tunedChannel.id);
  savePreference('ladimtv-favourites', [...favourites]);
  renderWatchList();
};
byId('watch-previous').onclick = () => changeWatchChannel(-1);
byId('watch-next').onclick = () => changeWatchChannel(1);
byId('watch-play').onclick = toggleWatchPlayback;
byId('watch-mute').onclick = () => { watchVideo.muted = !watchVideo.muted; };
for (const type of ['play', 'pause', 'volumechange']) watchVideo.addEventListener(type, updateMediaControls);
byId('watch-panel-channels').onclick = () => showPlayerMenu('guide');
byId('guide-controls').onclick = () => showPlayerMenu('controls');
byId('watch-panel-info').onclick = () => showProgrammeInfo(currentProgramme || nextProgramme);
const watchLanguageOpen=byId('watch-language-open');
watchLanguageOpen.textContent={cs:'Čeština',en:'English',sk:'Slovenčina'}[uiLanguage];
watchLanguageOpen.setAttribute('aria-label',tr("Jazyk"));
watchLanguageOpen.onclick=()=>{
  remoteMenuNavigation=true;clearTimeout(controlsTimer);
  languageDialog.showModal();
  for(const button of languageDialog.querySelectorAll('[data-watch-language]'))button.setAttribute('aria-pressed',String(button.dataset.watchLanguage===uiLanguage));
  languageDialog.querySelector(`[data-watch-language="${uiLanguage}"]`)?.focus();
};
for(const button of languageDialog.querySelectorAll('[data-watch-language]'))button.onclick=()=>{
  if(button.dataset.watchLanguage===uiLanguage){languageDialog.close();return;}
  try {localStorage.setItem('ladimtv-language',button.dataset.watchLanguage);}catch{languageDialog.close();return;}
  location.reload();
};
byId('watch-language-cancel').onclick=()=>languageDialog.close();
languageDialog.addEventListener('close',()=>{if(playerMenu==='controls')watchLanguageOpen.focus();scheduleControlsHide();});
byId('watch-shortcuts').onclick = () => {
  renderShortcuts();
  byId('shortcut-status').textContent = tr("Vyberte funkci a stiskněte tlačítko na klávesnici nebo ovladači.");
  shortcutDialog.showModal();
  scheduleControlsHide();
};
byId('close-shortcuts').onclick = () => shortcutDialog.close();
shortcutDialog.addEventListener('close', () => {
  shortcutCapture = undefined;
  scheduleControlsHide();
});
byId('reset-shortcuts').onclick = () => {
  customShortcuts = {};
  shortcutCapture = undefined;
  savePreference('ladimtv-watch-shortcuts', customShortcuts);
  renderShortcuts();
  byId('shortcut-status').textContent = tr("Výchozí tlačítka jsou obnovená.");
};
byId('watch-info-back').onclick = () => showPlayerMenu('guide');
byId('watch-back').onclick = exitWatch;
for (const button of document.querySelectorAll('[data-watch-close]')) button.onclick = () => showPlayerMenu('none');
watchScreen.addEventListener('click', (event) => {
  if (event.target === watchVideo || event.target === watchScreen) {
    showPlayerMenu(playerMenu === 'none' ? 'controls' : 'none');
  } else {
    scheduleControlsHide();
  }
});
byId('watch-fullscreen').onclick = async () => {
  try {
    if (document.fullscreenElement === watchScreen) await document.exitFullscreen();
    else await watchScreen.requestFullscreen();
  } catch {
    showWatchStatus(tr("Prohlížeč celou obrazovku v tomto režimu nepovolil."));
  }
};
byId('stop-watch').onclick = () => stopWatching();
byId('guide-stop').onclick = () => stopWatching();
byId('watch-retry').onclick = () => { if (tunedChannel) playChannel(tunedChannel); };
byId('watch-login-form').onsubmit = (event) => {
  event.preventDefault();
  busy(byId('watch-login'), tr("Přihlašuji…"), async () => {
    await api('watch/login', 'POST', {pin: byId('watch-pin').value});
    byId('watch-pin').value = '';
    notice();
    await startWatchMode();
  });
};
byId('watch-logout').onclick = () => busy(byId('watch-logout'), tr("Odhlašuji…"), async () => {
  await stopWatching();
  await api('watch/logout', 'POST');
  showWatchAuth();
});
document.addEventListener('keydown', navigateWatch);
window.addEventListener('pagehide', () => {
  if (activeView === 'watch') {
    timelineRequest?.abort();
    stopWatching();
  }
});
window.addEventListener('pageshow', (event) => {
  if (event.persisted && standaloneWatch && activeView === 'watch') openWatch();
});
setInterval(() => { if (activeView === 'watch' && programmeData.length) renderProgrammes(); }, 30_000);

hlsReady.then(() => {
if (standaloneWatch) {
  document.body.classList.add('watch-mode');
  byId('brand-link').href = '/watch';
  byId('watch-link').hidden = true;
  byId('watch-back').hidden = true;
  startWatchMode().catch((error) => notice(error.message, true));
} else {
  api('session').then((session) => {
    if (session.authenticated) return startAdmin();
    showAuth(session.setup);
  }).catch((error) => notice(error.message, true));
}

});

function setWatchIcon(button,icon,label){button.textContent=icon;button.title=label;button.setAttribute('aria-label',label);button.classList.add('icon-control');}
for(const [id,icon,label] of [['watch-panel-channels','☷',tr("Kanály a TV program")],['watch-panel-info','ⓘ',tr("Informace")],['watch-shortcuts','⌨',tr("Ovládání")],['watch-previous','⏮',tr("Předchozí")],['watch-next','⏭',tr("Další")],['watch-fullscreen','⛶',tr("Celá obrazovka")],['stop-watch','■',tr("Zastavit")],['watch-retry','⟳',tr("Zkusit znovu")]])setWatchIcon(byId(id),icon,label);
function watchTrackSource(type){
 const engine=watchAttempt?.engine;
 if(window.Hls && engine instanceof window.Hls){const tracks=type==='audio'?engine.audioTracks:engine.subtitleTracks;if(tracks?.length)return {tracks:Array.from(tracks),index:type==='audio'?engine.audioTrack:engine.subtitleTrack,engine};}
 const tracks=type==='audio'?watchVideo.audioTracks:watchVideo.textTracks;
 const list=Array.from(tracks||[]).filter(t=>type==='audio'||['subtitles','captions'].includes(t.kind));
 return {tracks:list,index:list.findIndex(t=>type==='audio'?t.enabled:t.mode==='showing')};
}
function updateWatchTracks(){for(const type of ['audio','subtitle']){const {tracks,index}=watchTrackSource(type);const select=byId(`watch-${type}`);const label=byId(`watch-${type}-label`);label.hidden=!watchAttempt||tracks.length<(type==='audio'?2:1);if(label.hidden)continue;const opts=tracks.map((t,i)=>option(String(i),t.name||t.label||t.lang||t.language||`${type==='audio'?tr("Zvuk"):tr("Titulky")} ${i+1}`));if(type==='subtitle')opts.unshift(option('-1',tr("Vypnuto")));select.replaceChildren(...opts);select.value=String(index);}}
for(const type of ['audio','subtitle'])byId(`watch-${type}`).onchange=()=>{const {tracks,engine}=watchTrackSource(type);const index=Number(byId(`watch-${type}`).value);if(engine){if(type==='audio')engine.audioTrack=index;else {engine.subtitleTrack=index;engine.subtitleDisplay=index>=0;}}else tracks.forEach((t,i)=>{if(type==='audio')t.enabled=i===index;else t.mode=i===index?'showing':'disabled';});};
watchVideo.addEventListener('loadedmetadata',updateWatchTracks);
for(const list of [watchVideo.audioTracks,watchVideo.textTracks])for(const event of ['addtrack','removetrack','change'])list?.addEventListener?.(event,updateWatchTracks);
