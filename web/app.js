'use strict';

const byId = (id) => document.getElementById(id);
const element = (tag, text = '', className = '') => {
  const node = document.createElement(tag);
  node.textContent = text;
  node.className = className;
  return node;
};
const option = (value, label) => new Option(label, value);
const normalize = (value) => value.toLocaleLowerCase('cs').normalize('NFD').replace(/\p{M}/gu, '');
const date = (value) => new Date(value).toLocaleString(uiLocale, {dateStyle: 'medium', timeStyle: 'short'});
const hasDate = (value) => value && !value.startsWith('0001-');
const standaloneWatch = location.pathname === '/watch';
let state, channels = [], activeView, setup = false;
let editing = null, guideRequest = 0, guideTimer;
let selectedGuide = '', guideLabel = '', epgFocus = -1, dragging;
const views = ['channels', 'watch', 'sources', 'system'];
let batchMode = false, batchPending = false, editTargets = [];
let reloadPending = false, streamURLsVisible = false;
let sortColumn = "number", sortDirection = 1, backupIDs = [], backupFocus = -1;
let editorSaving = false, resetNumbering = false, logoCheckTimer, logoCheckVersion = 0;
const selectedChannels = new Set();
const editedFields = new Set();

async function api(path, method = 'GET', payload, signal) {
  const headers = {'X-LadimTV': '1'};
  let body = payload;
  if (payload !== undefined && !(payload instanceof Blob)) {
    headers['Content-Type'] = 'application/json';
    body = JSON.stringify(payload);
  }
  const response = await fetch(`/api/${path}`, {method, headers, body, signal});
  if (response.status === 204) return;
  const data = await response.json();
  if (!response.ok) {
    if (response.status === 401 && path !== 'login') {
      if (standaloneWatch) showWatchAuth();
      else showAuth(false);
    }
    throw new Error(trDiagnostic(data.error) || tr("Požadavek se nepodařilo dokončit."));
  }
  return data;
}

function notice(message = '', error = false) {
  const box = byId('notice');
  box.textContent = message;
  box.classList.toggle('error', error);
  box.hidden = !message;
}

async function busy(button, label, action, onError = (error) => notice(error.message, true)) {
  const text = button.textContent;
  button.disabled = true;
  button.textContent = label;
  try {
    await action();
  } catch (error) {
    onError(error);
  } finally {
    button.disabled = false;
    button.textContent = text;
  }
}

function showAuth(firstRun) {
  setup = firstRun;
  resetAccountForms();
  byId('forgot-password').hidden = firstRun;
  byId('forgot-password').open = false;
  byId('recover-form').reset();
  byId('navigation').hidden = true;
  byId('logout').hidden = true;
  for (const view of views) byId(`${view}-view`).hidden = true;
  stopWatching();
  activeView = null;
  document.body.classList.remove('player-open');
  if (byId('preview').open) byId('preview').close();
  if (byId('editor').open) byId('editor').close();
  if (byId('rewrite-streams').open) byId('rewrite-streams').close();
  byId('auth').hidden = false;
  batchMode = false;
  selectedChannels.clear();
  byId('auth-title').textContent = firstRun ? tr("Nastavit přístup") : tr("Přihlášení");
  byId('auth-intro').textContent = firstRun ? tr("Zvolte heslo do správy LadímTV. Použijte alespoň 10 znaků.") : tr("Zadejte heslo do správy playlistu.");
  byId('password').autocomplete = firstRun ? 'new-password' : 'current-password';
  byId('password').minLength = firstRun ? 10 : 1;
  byId('password').value = '';
  byId('login').textContent = firstRun ? tr("Nastavit heslo") : tr("Přihlásit se");
  byId('password').focus();
}

function showView(view) {
  if (activeView === 'watch' && view !== 'watch') stopWatching();
  document.body.classList.toggle('player-open', view === 'watch');
  if(activeView === 'system' && view !== 'system') resetAccountForms();
  activeView = view;
  for (const name of views) {
    byId(`${name}-view`).hidden = name !== view;
    const tab = document.querySelector(`nav [data-view="${name}"]`);
    if (name === view) tab.setAttribute('aria-current', 'page');
    else tab.removeAttribute('aria-current');
  }
  if (view === 'system') Promise.all([loadBackups(), loadPlaybackLog(), loadEPGLog()]).catch((error) => notice(error.message, true));
  if (view === 'watch') openWatch();
}

async function load() {
  [state, channels] = await Promise.all([api('state'), api('channels')]);
  renderState();
  renderChannels();
}

async function startAdmin() {
  await load();
  byId('auth').hidden = true;
  byId('navigation').hidden = false;
  byId('logout').hidden = false;
  const requestedView = new URLSearchParams(location.search).get('view');
  const defaultView = channels.length ? 'channels' : 'sources';
  showView(views.includes(requestedView) ? requestedView : defaultView);
}

function guideSourceLabel(match) { return match.key?.startsWith('seznam:') ? tr('Seznam.cz (integrované EPG)') : match.source; }

function sourceStatus(status) {
  if (status?.error) {
    return `${trDiagnostic(status.error)}${hasDate(status.updated) ? tr(" · Poslední úspěšné načtení {0}", date(status.updated)) : ''}`;
  }
  return hasDate(status?.updated) ? tr("Načteno {0}", date(status.updated)) : tr("Čeká na načtení");
}

function renderState() {
  const {settings} = state;
  byId('sources-title').textContent = settings.playlistUrl ? tr("Zdroje") : tr("Dokončení nastavení");
  byId('sources-intro').textContent = settings.playlistUrl ? tr("Načtěte seznam kanálů a TV program.") : tr("Přidejte playlist, případný zdroj EPG a nastavte přehrávání.");
  byId('playlist-url').value = settings.playlistUrl;
  fillSchedule('playlist', settings.playlistCalendar, settings.refreshHours);
  fillSchedule('guide', settings.guideCalendar, settings.guideRefreshHours ?? settings.refreshHours);
  fillSchedule('seznam', settings.seznam.calendar, settings.seznam.refreshHours);
  byId('seznam-enabled').checked = settings.seznam.enabled;
  byId('seznam-days').value = settings.seznam.days;
  byId('seznam-api-key').value = settings.seznam.apiKey || '';
  byId('backup-daily').checked = settings.backupDaily;
  byId('backup-keep').value = settings.backupKeep;
  byId('player-pin').value = settings.playerPin;
  byId('stream-limit').value = settings.streamLimit;
  byId('direct-playback').checked = settings.directPlayback;
  byId('web-transcode').checked = settings.webTranscode;
  byId('stream-height').value = settings.streamHeight;
  byId('ffmpeg-encoder').value=settings.ffmpegEncoder||'software';
  fillFFmpegDeviceOptions(settings.ffmpegDevice || '', []);
  renderFFmpegControls();
  if (settings.ffmpegEncoder && settings.ffmpegEncoder !== 'software') scanFFmpegDevices();
  byId('ffmpeg-latency').checked=Boolean(settings.ffmpegLowLatency);
  renderQualityHint();
  byId('guide-sources').replaceChildren();
  (settings.guides || []).forEach((guide, index) => addGuide(guide, state.guideIds[index]));
  guideRowCount();
  renderSourceStatuses();
  byId('playlist-output').value = `${location.origin}/p/${settings.playerPin}`;
  byId('guide-output').value = `${location.origin}/e/${settings.playerPin}`;
  const build = state.build;
  byId('build-version').textContent = build.version || '—';
  byId('build-number').textContent = build.build || '—';
  byId('build-time').textContent = build.builtAt ? date(build.builtAt) : tr("Místní sestavení");
  byId('build-platform').textContent = `${build.platform} · ${build.go}`;
}

function guideRowCount() {
  const count = byId('guide-sources').childElementCount;
  byId('no-guides').hidden = count > 0;
  byId('add-guide').disabled = count >= 12;
}

function addGuide(guide = {name: '', url: ''}, id = '') {
  const row = element('div', '', 'guide-line');
  const nameLabel = element('label', tr("Název zdroje"));
  const name = element('input');
  name.name = 'guide-name';
  name.value = guide.name;
  name.maxLength = 150;
  name.placeholder = tr("Např. Český program");
  name.required = true;
  nameLabel.append(name);
  const urlLabel = element('label', tr("URL programu"));
  const url = element('input');
  url.type = 'url';
  url.spellcheck = false;
  url.name = 'guide-url';
  url.value = guide.url;
  url.maxLength = 8192;
  url.placeholder = 'https://poskytovatel.example/epg.xml.gz';
  url.required = true;
  urlLabel.append(url);
  const remove = element('button', tr("Odebrat"));
  remove.type = 'button';
  remove.onclick = () => { row.remove(); guideRowCount(); };
  const reload = element('button', tr("Znovu načíst"));
  reload.type = 'button';
  reload.disabled = !id || reloadPending;
  reload.dataset.reloadGuide = id;
  reload.onclick = () => reloadSource(reload, id);
  const actions = element('div', '', 'source-actions');
  actions.append(reload, remove);
  url.oninput = renderSourceStatuses;
  row.append(nameLabel, urlLabel, actions, element('p', '', 'source-state muted'));
  byId('guide-sources').append(row);
  guideRowCount();
  return name;
}

const scheduleHourIds = {playlist:'refresh-hours', guide:'guide-refresh-hours', seznam:'seznam-hours'};
function calendarForm(prefix) {
  if (byId(`${prefix}-schedule-mode`).value !== 'calendar') return {days:0,hour:0,weekday:0};
  return {days:Number(byId(`${prefix}-calendar-days`).value),hour:Number(byId(`${prefix}-calendar-hour`).value),weekday:Number(byId(`${prefix}-calendar-weekday`).value)};
}
function scheduleHours(prefix) {
  const mode=byId(`${prefix}-schedule-mode`).value;
  if(mode==='manual') return 0;
  return mode==='calendar' ? (state ? savedSchedule(prefix)[1] : 0) : Number(byId(scheduleHourIds[prefix]).value);
}
function fillSchedule(prefix,data,hours) {
  byId(`${prefix}-schedule-mode`).value=data?.days>0?'calendar':hours>0?'hours':'manual';
  byId(scheduleHourIds[prefix]).value=hours || 12;
  for(const k of ['days','hour','weekday']) byId(`${prefix}-calendar-${k}`).value=data?.[k] || (k==='days'?1:0);
  renderScheduleMode(prefix);
}
function renderScheduleMode(prefix) {
  const mode=byId(`${prefix}-schedule-mode`).value;
  const hourly=byId(`${prefix}-schedule-hours`), calendar=byId(`${prefix}-schedule-calendar`);
  hourly.hidden=mode!=='hours'; calendar.hidden=mode!=='calendar';
  for(const field of hourly.querySelectorAll('input,select')) field.disabled=hourly.hidden;
  for(const field of calendar.querySelectorAll('input,select')) field.disabled=calendar.hidden;
}
function savedSchedule(prefix) {
  const s=state.settings;
  return prefix==='playlist'?[s.playlistCalendar,s.refreshHours]:prefix==='guide'?[s.guideCalendar,s.guideRefreshHours??s.refreshHours]:[s.seznam.calendar,s.seznam.refreshHours];
}
function scheduleChanged(prefix) {
  const [calendar,hours]=savedSchedule(prefix), form=calendarForm(prefix), mode=byId(`${prefix}-schedule-mode`).value;
  const savedMode=calendar?.days>0?'calendar':hours>0?'hours':'manual';
  return mode!==savedMode || (mode==='hours' && scheduleHours(prefix)!==hours) || (mode==='calendar' && ['days','hour','weekday'].some(k=>form[k]!==calendar?.[k]));
}
function renderRefreshSchedules() {
  if (!state) return;
  for(const prefix of Object.keys(scheduleHourIds)) {
    const node=byId(`${prefix}-schedule-next`), status=state.refreshSchedules?.[prefix];
    if(scheduleChanged(prefix) || (prefix==='seznam' && byId('seznam-enabled').checked!==state.settings.seznam.enabled)) {node.textContent=tr("Nejprve uložte nastavení.");continue;}
    if(prefix==='seznam' && state.seznamRunning) {node.textContent=tr("Aktualizace právě probíhá.");continue;}
    if(!status?.enabled) {node.textContent=tr("Zdroj není aktivní.");continue;}
    if(!status.next) {node.textContent=tr("Automatická aktualizace vypnuta.");continue;}
    if(status.due) {node.textContent=tr("Čeká na nejbližší spuštění plánovače.");continue;}
    // Use the server's offset-bearing wall-clock time, not the browser timezone.
    const next=new Date(status.next);
    let label;
    try {label=new Intl.DateTimeFormat(uiLocale,{dateStyle:'medium',timeStyle:'short',timeZone:state.nasTimezone}).format(next);}
    catch (_) {
      // Go's local zone may be named "Local", not an IANA zone. Preserve the server's wall clock from the ISO timestamp.
      const wall=new Date(status.next.slice(0,19)+'Z');
      label=new Intl.DateTimeFormat(uiLocale,{dateStyle:'medium',timeStyle:'short',timeZone:'UTC'}).format(wall);
    }
    node.textContent=tr("Příští spuštění: {0} (čas serveru)",label);
  }
}
const ffmpegPermissionHint=()=>tr("Přístup ke GPU byl odmítnut. Aktualizujte balíček s prostředkem video-driver, restartujte službu a znovu spusťte test. Pokud chyba trvá, ověřte práva účtu ladimtv k render zařízení v DSM.");
const ffmpegPermissionDenied=error=>/permission denied|operation not permitted|access denied/i.test(error||'');
let ffmpegDevicesRequest=0;
function fillFFmpegDeviceOptions(selected,devices) {
  const input=byId('ffmpeg-device');
  input.replaceChildren(option('',tr("Automaticky (nalezené zařízení)")));
  for(const d of devices) input.append(option(d.path,d.path+' · '+tr(d.accessible?'Dostupné':'Nedostupné')));
  if(selected && !devices.some(d=>d.path===selected)) input.append(option(selected,selected+' · '+tr("Nenalezeno")));
  input.value=selected;
}
function renderFFmpegControls() {
  const hardware=byId('ffmpeg-encoder').value!=='software';
  byId('ffmpeg-hardware').hidden=!hardware;
  byId('test-ffmpeg-device').disabled=!state?.transcoding;
  byId('ffmpeg-test-result').hidden=true;
}
async function scanFFmpegDevices() {
  const request=++ffmpegDevicesRequest;
  const status=byId('ffmpeg-device-status');
  status.textContent=tr("Vyhledávám render zařízení…");
  try {
    const data=await api('ffmpeg-devices');if(request!==ffmpegDevicesRequest)return;
    fillFFmpegDeviceOptions(byId('ffmpeg-device').value,data.devices||[]);
    status.textContent=data.devices?.length?tr("Nalezeno zařízení: {0}, dostupných pro službu: {1}.",data.devices.length,data.devices.filter(d=>d.accessible).length):tr("Na serveru nebylo nalezeno žádné /dev/dri/renderD* zařízení.");
    const details=(data.devices||[]).filter(d=>!d.accessible).map(d=>`${d.path}: ${d.error}`).join(' · ');
    if(details)status.textContent+=' '+details;
    if((data.devices||[]).some(d=>ffmpegPermissionDenied(d.error)))status.textContent+=' '+ffmpegPermissionHint();
    byId('test-ffmpeg-device').disabled=!data.ffmpeg;
  } catch(error) {if(request===ffmpegDevicesRequest)status.textContent=error.message;}
}
function seznamForm() {
  return {calendar:calendarForm('seznam'), enabled: byId('seznam-enabled').checked, refreshHours: scheduleHours('seznam'), days: Number(byId('seznam-days').value), apiKey: byId('seznam-api-key').value.trim()};
}

function renderSeznamStatus() {
  const saved = state.settings.seznam, form = seznamForm();
  const changed = scheduleChanged('seznam') || ['enabled','days','apiKey'].some(key=>form[key] !== (saved[key] ?? '')); 
  const status = state.seznamStatus;
  byId('reload-seznam').disabled = reloadPending || changed || !saved.enabled || state.seznamRunning;
  const label = byId('seznam-state');
  label.textContent = changed ? tr("Nejprve uložte nastavení.") : !saved.enabled ? tr("Vypnuto.") : state.seznamRunning ? (trDiagnostic(state.seznamProgress) || tr("Probíhá stahování EPG na serveru…")) : sourceStatus(status);
  label.classList.toggle('error', !changed && saved.enabled && !state.seznamRunning && Boolean(status?.error));
  const parts = [];
  if (saved.enabled && hasDate(status?.updated)) {
    parts.push(tr("{0} stanic v katalogu", status.channelCount || 0), tr("{0} s pořady", status.coveredChannels || 0), tr("{0} pořadů", status.programmeCount || 0));
    if (hasDate(status.coverageUntil)) parts.push(tr("Nejzazší konec pořadu {0}", date(status.coverageUntil)));
  }
  byId('seznam-coverage').textContent = parts.join(' · ');
}

function renderSourceStatuses() {
  renderSeznamStatus();
  renderRefreshSchedules();
  const {settings, playlist} = state;
  const playlistURL = byId('playlist-url').value.trim();
  const playlistChanged = playlistURL !== settings.playlistUrl;
  byId('reload-playlist').disabled = reloadPending || !playlistURL || playlistChanged;
  byId('playlist-state').textContent = playlistChanged ? tr("Nejprve uložte nastavení.") : playlistURL ? sourceStatus(playlist) : tr("Přidejte adresu od svého poskytovatele.");
  byId('playlist-state').classList.toggle('error', !playlistChanged && Boolean(playlist.error));
  for (const button of byId('guide-sources').querySelectorAll('[data-reload-guide]')) {
    const row = button.closest('.guide-line');
    const index = state.guideIds.indexOf(button.dataset.reloadGuide);
    const changed = index < 0 || settings.guides[index].url !== row.querySelector('[name="guide-url"]').value.trim();
    const status = state.guides[index];
    button.disabled = reloadPending || changed;
    const label = row.querySelector('.source-state');
    label.textContent = changed ? tr("Nejprve uložte nastavení.") : sourceStatus(status);
    label.classList.toggle('error', !changed && Boolean(status?.error));
  }
}

function renderQualityHint() {
  const direct = byId('direct-playback').checked;
  const web = byId('web-transcode');
  web.disabled = !state.transcoding;
  byId('web-transcode-hint').textContent = state.transcoding
    ? tr("Web začne převodem FFmpeg. Původní kvalita v kompatibilním režimu použije limit 720p, volba FFmpeg – původní rozlišení nebude zmenšovat obraz.")
    : tr("Tato volba vyžaduje dostupný FFmpeg na Synology.");
  byId('stream-height').disabled = direct && (web.disabled || !web.checked);
  byId('quality-hint').textContent = direct ? tr("Kvalitu přímého přehrávání v externích přehrávačích určuje poskytovatel.")
    : state.transcoding ? tr("Při výběru 720p nebo 480p převádí FFmpeg streamy pro externí přehrávače.")
    : tr("Nižší kvalita využije dostupnou variantu HLS. Pro zmenšení ostatních streamů je potřeba FFmpeg.");
}

function formSettings() {
  return {
    ...state.settings,
    playlistUrl: byId('playlist-url').value.trim(),
    playerPin: byId('player-pin').value.trim(),
    streamLimit: Number(byId('stream-limit').value),
    directPlayback: byId('direct-playback').checked,
    webTranscode: byId('web-transcode').checked,
    streamHeight: Number(byId('stream-height').value),
    ffmpegEncoder:byId('ffmpeg-encoder').value,ffmpegDevice:byId('ffmpeg-device').value.trim(),ffmpegLowLatency:byId('ffmpeg-latency').checked,
    playlistCalendar:calendarForm('playlist'), guideCalendar:calendarForm('guide'),
    refreshHours: scheduleHours('playlist'),
    guideRefreshHours: scheduleHours('guide'),
    seznam: seznamForm(),
    guides: Array.from(byId('guide-sources').children, (row) => ({
      name: row.querySelector('[name="guide-name"]').value.trim(),
      url: row.querySelector('[name="guide-url"]').value.trim(),
    })),
  };
}

async function waitForSeznam() {
  while (state.seznamRunning) {
    await new Promise(resolve => setTimeout(resolve, 3000));
    state = await api('state');
    renderSourceStatuses();
  }
}

async function refresh() {
  notice(tr("Načítám playlist a TV program…"));
  state = await api('refresh', 'POST');
  await waitForSeznam();
  channels = await api('channels');
  renderState();
  renderChannels();
  const problems = [state.playlist, ...state.guides, ...(state.settings.seznam.enabled ? [state.seznamStatus] : [])].filter((status) => status.error);
  notice(problems.length ? tr("Některé zdroje se nepodařilo načíst. Podrobnosti jsou u jednotlivých zdrojů.") : tr("Zdroje jsou aktualizované."), problems.length > 0);
  return problems.length === 0;
}

async function reloadSource(button, id) {
  if (reloadPending) return;
  reloadPending = true;
  renderSourceStatuses();
  await busy(button, tr("Načítám…"), async () => {
    const wasEmpty = channels.length === 0;
    state = await api(`refresh/${id}`, 'POST');
    if (id === 'seznam') {
      renderSourceStatuses();
      await waitForSeznam();
    }
    channels = await api('channels');
    renderChannels();
    const status = id === 'playlist' ? state.playlist : id === 'seznam' ? state.seznamStatus : state.guides[state.guideIds.indexOf(id)];
    notice(trDiagnostic(status?.error) || tr("Zdroj je aktualizovaný."), Boolean(status?.error));
    if (id === 'playlist' && wasEmpty && channels.length && activeView === 'sources') showView('channels');
  });
  reloadPending = false;
  if (state) renderSourceStatuses();
}

function renderChannels() {
  const visible = channels.filter((ch) => !ch.edit.hidden);
  const matched = visible.filter((ch) => ch.match.key).length;
  byId('channel-summary').textContent = tr("{0} v playlistu · {1} s EPG · {2} skrytých", visible.length, matched, channels.length - visible.length);
  const groups = [...new Set(channels.map((ch) => ch.group).filter(Boolean))].sort((a, b) => a.localeCompare(b, uiLocale));
  const dropdown = byId('channel-group');
  const current = dropdown.value;
  dropdown.replaceChildren(option('', tr("Všechny skupiny")), ...groups.map((group) => option(group, group)));
  dropdown.value = groups.includes(current) ? current : '';
  byId('group-options').replaceChildren(...groups.map((group) => option(group, group)));
  const ids = new Set(channels.map((ch) => ch.id));
  for (const id of selectedChannels) {
    if (!ids.has(id)) selectedChannels.delete(id);
  }
  renderRows();
}

function filteredChannels() {
  const term = normalize(byId('channel-search').value.trim());
  const group = byId('channel-group').value;
  const status = byId('channel-status').value;
  return channels.filter((ch) => {
    if (group && ch.group !== group) return false;
    if (status === 'visible' && ch.edit.hidden) return false;
    if (status === 'hidden' && !ch.edit.hidden) return false;
    if (status === 'unguided' && ch.match.key) return false;
    if (status === 'broken' && !ch.edit.broken) return false;
    if (status === 'new' && !ch.edit.new) return false;
    return !term || normalize(`${ch.name} ${ch.originalName} ${ch.match.name || ''} ${ch.match.source || ''} ${ch.match.id || ''} ${ch.edit.epg || ''}`).includes(term) || String(ch.number) === term;
  }).sort((a,b) => sortDirection * (sortColumn === 'number' ? a.number-b.number : String(sortColumn === 'epg' ? a.match.name || '' : a[sortColumn] || '').localeCompare(String(sortColumn === 'epg' ? b.match.name || '' : b[sortColumn] || ''),uiLocale,{numeric:true,sensitivity:'base'})));

}

document.querySelectorAll('[data-sort]').forEach(button => button.onclick = () => {
  const key=button.dataset.sort; sortDirection=sortColumn===key?-sortDirection:1; sortColumn=key; renderRows();
});
function renderRows() {
  document.querySelectorAll('[data-sort]').forEach(button => {button.textContent=({number:tr("Číslo"),name:tr("Kanál"),group:tr("Skupina"),epg:tr("TV program")})[button.dataset.sort]+(button.dataset.sort===sortColumn?(sortDirection===1?' ↑':' ↓'):'');});
  const filtered = filteredChannels();
  const rows = document.createDocumentFragment();
  for (const channel of filtered) rows.append(channelRow(channel));
  byId('channel-rows').replaceChildren(rows);
  byId('channel-rows').classList.toggle('in-batch', batchMode);
  const empty = byId('empty-channels');
  empty.hidden = filtered.length > 0;
  empty.textContent = channels.length ? tr("Žádný kanál neodpovídá vyhledávání.") : tr("Zatím nejsou načteny žádné kanály. Playlist přidáte v záložce Zdroje.");
  byId('channel-results').textContent = tr("Zobrazeno {0} z {1}", filtered.length, channels.length);
  byId('batch-tools').hidden = !batchMode;
  byId('batch-toggle').setAttribute('aria-pressed', String(batchMode));
  byId('batch-toggle').textContent = batchMode ? tr("Ukončit hromadné úpravy") : tr("Hromadné úpravy");
  renderSelection();
}

function renderSelection() {
  let displayed = 0, checked = 0;
  for (const input of byId('channel-rows').querySelectorAll('.channel-checkbox')) {
    displayed++;
    input.checked = selectedChannels.has(input.value);
    input.disabled = batchPending;
    input.closest('tr').classList.toggle('is-selected', input.checked);
    if (input.checked) checked++;
  }
  const all = byId('select-channels');
  all.checked = displayed > 0 && checked === displayed;
  all.indeterminate = checked > 0 && checked < displayed;
  all.disabled = !displayed || batchPending;
  const count = selectedChannels.size;
  byId('batch-count').textContent = tr("Vybráno {0}{1}", count, count > checked ? tr(" · mimo filtr {0}", count - checked) : '');
  for (const id of ['batch-edit', 'batch-hide', 'batch-show', 'batch-clear']) byId(id).disabled = !count || batchPending;
  byId('batch-toggle').disabled = batchPending;
}

function targetChannels(id) {
  return batchMode && selectedChannels.has(id) ? [...selectedChannels] : [id];
}

async function changeChannels(ids, patch) {
  await api('channels', 'PATCH', {ids, patch});
  channels = await api('channels');
}

async function setSelectedVisibility(hidden) {
  const ids = [...selectedChannels];
  if (!ids.length || batchPending) return;
  batchPending = true;
  renderSelection();
  try {
    await changeChannels(ids, {hidden});
    renderChannels();
    notice(tr("{0} kanálů: {1}.", hidden ? tr("Skryto") : tr("Zobrazeno"), ids.length));
  } catch (error) {
    notice(error.message, true);
  } finally {
    batchPending = false;
    renderSelection();
  }
}

function channelLogo(channel) {
  const fallback = channel.name.slice(0, 2).toLocaleUpperCase('cs');
  const thumbnail = element('span', fallback, 'station-image');
  if (/^https?:\/\//i.test(channel.logo)) {
    const image = element('img');
    image.alt = '';
    image.loading = 'lazy';
    image.referrerPolicy = 'no-referrer';
    image.onerror = () => { thumbnail.textContent = fallback; };
    image.src = channel.logo;
    thumbnail.replaceChildren(image);
  }
  return thumbnail;
}

function channelNames(channel) {
  const names = element('span', '', 'channel-names');
  names.append(element('span', channel.name));
  if (channel.originalName && channel.originalName !== channel.name) {
    names.append(element('span', channel.originalName, 'original-name'));
  }
  return names;
}

async function moveChannel(id, target, after) {
  try {
    await api('order', 'PUT', {id, target, after});
    channels = await api('channels');
    renderChannels();
    document.querySelector(`[data-grip="${id}"]`)?.focus();
  } catch (error) {
    notice(error.message, true);
  }
}

function channelRow(channel) {
  const row = element('tr', '', 'row-main');
  const channelCell = element('td');
  const item = element('div', '', 'station');
  if (batchMode) {
    const checkbox = element('input', '', 'channel-checkbox');
    checkbox.type = 'checkbox';
    checkbox.value = channel.id;
    checkbox.setAttribute('aria-label', tr("Vybrat {0}", channel.name));
    checkbox.onchange = () => {
      if (checkbox.checked) selectedChannels.add(channel.id);
      else selectedChannels.delete(channel.id);
      renderSelection();
    };
    item.append(checkbox);
  }
  const grip = element('button', '⠿', 'grip');
  grip.type = 'button';
  grip.draggable = sortColumn === "number" && sortDirection === 1;
  grip.disabled = !grip.draggable;
  grip.dataset.grip = channel.id;
  grip.title = tr("Přetáhnout nebo použít šipky nahoru a dolů");
  grip.setAttribute('aria-label', tr("Přesunout {0}", channel.name));
  grip.ondragstart = (event) => {
    dragging = channel.id;
    event.dataTransfer.effectAllowed = 'move';
    event.dataTransfer.setData('text/plain', channel.id);
    row.classList.add('dragging');
  };
  grip.ondragend = () => {
    dragging = undefined;
    document.querySelectorAll('.dragging, .drop-before, .drop-after').forEach((tr) => tr.classList.remove('dragging', 'drop-before', 'drop-after'));
  };
  row.ondragover = (event) => {
    if (!dragging || dragging === channel.id) return;
    event.preventDefault();
    const bounds = row.getBoundingClientRect();
    const after = event.clientY > bounds.top + bounds.height / 2;
    row.classList.toggle('drop-after', after);
    row.classList.toggle('drop-before', !after);
  };
  row.ondragleave = (event) => {
    if (!row.contains(event.relatedTarget)) row.classList.remove('drop-before', 'drop-after');
  };
  row.ondrop = (event) => {
    if (!dragging || dragging === channel.id) return;
    event.preventDefault();
    moveChannel(dragging, channel.id, row.classList.contains('drop-after'));
    row.classList.remove('drop-before', 'drop-after');
  };
  grip.onkeydown = (event) => {
    if (!['ArrowUp', 'ArrowDown'].includes(event.key)) return;
    event.preventDefault();
    const list = filteredChannels();
    const after = event.key === 'ArrowDown';
    const neighbour = list[list.findIndex((ch) => ch.id === channel.id) + (after ? 1 : -1)];
    if (neighbour) moveChannel(channel.id, neighbour.id, after);
  };
  const number = element('input', '', 'channel-number');
  number.type = 'number';
  number.inputMode = 'numeric';
  number.min = '0';
  number.max = '999999';
  number.value = channel.number;
  number.setAttribute('aria-label', tr("Číslo kanálu {0}", channel.name));
  number.onkeydown = (event) => {
    if (event.key === 'Enter') number.blur();
    if (event.key === 'Escape') { number.value = channel.number; number.blur(); }
  };
  number.onchange = async () => {
    const value = Number(number.value);
    if (!number.checkValidity() || value === channel.number) { number.value = channel.number; return; }
    number.disabled = true;
    try {
      const ids = targetChannels(channel.id);
      if (ids.length > 1) await changeChannels(ids, {number: value});
      else {
        await api(`channels/${channel.id}/number`, 'PUT', {number: value});
        channels = await api('channels');
      }
      renderChannels();
      byId('channel-rows').querySelector(`[data-channel="${channel.id}"]`)?.scrollIntoView({block: 'nearest'});
    } catch (error) {
      notice(error.message, true);
      number.value = channel.number;
    } finally {
      number.disabled = false;
    }
  };
  const identity = element('button', '', 'channel-identity');
  identity.type = 'button';
  identity.append(channelLogo(channel), channelNames(channel));
  identity.setAttribute('aria-label', tr("Upravit {0}", channel.name));
  identity.onclick = () => editChannel(channel);
  item.append(grip, number, identity);
  if (channel.edit.hidden) item.append(element('span', tr("Skrytý"), 'tag'));
  if (channel.edit.new) item.append(element('span', tr("Nový"), 'tag tag-new'));
  channelCell.append(item);
  const backups = channelBackupIDs(channel);
  if (backups.length) channelCell.append(element('div', backups.map((id,i)=>`${i+1}. ${channels.find(ch=>ch.id===id)?.name || tr("Nedostupný kanál")}`).join(' · '), 'muted backup-summary'));
  if (channel.edit.broken || channel.edit.note) {
    const problem = element('div', '', 'channel-problem');
    if (channel.edit.broken) problem.append(element('span', tr("Nefunkční"), 'tag tag-broken'));
    if (channel.edit.note) {
      const note = element('span', channel.edit.note, 'channel-note');
      note.title = channel.edit.note;
      problem.append(note);
    }
    channelCell.append(problem);
  }
  if (streamURLsVisible && channel.streamUrl) {
    channelCell.append(element('p', channel.streamUrl, 'stream-url'));
  }
  const guideCell = element('td', channel.match.name || '—');
  if (channel.match.source) guideCell.append(element('div', guideSourceLabel(channel.match), 'muted'));
  const actions = element('td');
  if (channel.kind) {
    const play = element('button', tr("Přehrát"));
    play.type = 'button';
    play.setAttribute('aria-label', tr("Přehrát {0}", channel.name));
    play.onclick = () => openPreview(channel);
    actions.append(play);
  }
  row.onclick = (event) => { if (!event.target.closest('button,input,.stream-url')) editChannel(channel); };
  row.dataset.channel = channel.id;
  row.append(channelCell, element('td', channel.group || '—'), guideCell, actions);
  return row;
}

const autoGuide = tr("Automaticky podle ID nebo názvu (externí EPG)");
const noGuide = tr("Bez TV programu");

function editChannel(channel) {
  if (batchPending) return;
  editing = channel;
  editTargets = targetChannels(channel.id);
  editedFields.clear();
  resetNumbering = false;
  const batch = editTargets.length > 1;
  byId('editor-title').textContent = batch ? tr("Hromadná úprava · {0} kanálů", editTargets.length) : channel.name;
  byId('batch-edit-hint').hidden = !batch;
  byId('save-edit').textContent = batch ? tr("Uložit pro {0} kanálů", editTargets.length) : tr("Uložit kanál");
  byId('edit-original').textContent = tr("Původní název · {0}", channel.originalName);
  byId('edit-name').value = channel.edit.name;
  byId('edit-name').placeholder = channel.originalName;
  byId('edit-group').value = channel.edit.group;
  byId('edit-group').placeholder = channel.originalGroup || tr("Bez skupiny");
  byId('edit-logo').value = channel.edit.logo;
  byId('edit-no-logo').checked = Boolean(channel.edit.noLogo);
  byId('edit-logo').placeholder = channel.originalLogo || tr("Logo z TV programu");
  byId('edit-number').value = channel.edit.new ? 0 : channel.edit.number || '';
  byId('edit-number').placeholder = channel.number;
  byId('edit-hidden').checked = channel.edit.hidden;
  byId('edit-broken').checked = Boolean(channel.edit.broken);
  byId('edit-note').value = channel.edit.note || '';
  byId('edit-stream-url').textContent = channel.streamUrl || '—';
  byId('edit-preview').disabled = !channel.kind;
  selectedGuide = channel.edit.epg;
  byId('edit-guide-source').value = selectedGuide.startsWith('seznam:') ? 'seznam' : '';
  guideLabel = selectedGuide === '' ? autoGuide : selectedGuide === '-' ? noGuide : channel.match.name || tr("Dřívější přiřazení je nedostupné");
  closeGuideOptions();
  backupIDs = channelBackupIDs(channel);
  closeBackupPicker();
  byId('edit-quality').value = channel.edit.quality || '';
  renderBackupPicker();
  byId('editor-error').hidden = true;
  byId('edit-match').textContent = channel.match.name ? tr("Aktuálně {0} · {1}", channel.match.name, guideSourceLabel(channel.match)) : tr("Kanál zatím nemá přiřazený TV program.");
  checkLogo();
  byId('editor').showModal();
  byId('editor').querySelector('.editor-body').scrollTop = 0;
}

function channelBackupIDs(channel) {
  return channel.edit.backups ? channel.edit.backups.split(',') : channel.edit.backup ? [channel.edit.backup] : [];
}
function closeBackupPicker() {
  const input=byId('edit-backup-search');
  byId('backup-popup').hidden=true;
  input.value='';input.setAttribute('aria-expanded','false');input.removeAttribute('aria-activedescendant');
  backupFocus=-1;
}
function backupNameNode(ch,id) {
  const block=element('div','','backup-name');
  if(!ch) {block.append(element('strong',tr("Nedostupný ({0})",id)));return block;}
  const name=element('strong',`${ch.number} · ${ch.name}${ch.edit?.hidden?' · '+tr("Skrytý"):''}`);name.title=name.textContent;
  const original=element('span',tr("Původní název · {0}",ch.originalName||ch.name),'muted backup-original');original.title=original.textContent;
  block.append(name,original);
  return block;
}
// Keep both search lists inside the visible editor, without changing its layout.
function positionComboPopup(input, popup) {
  popup.classList.remove('opens-up');
  const bounds=byId('editor').querySelector('.editor-body').getBoundingClientRect();
  const anchor=input.getBoundingClientRect();
  const below=Math.max(0,bounds.bottom-anchor.bottom-8), above=Math.max(0,anchor.top-bounds.top-8);
  const preferred=240;
  const up=below<preferred && above>below;
  popup.classList.toggle('opens-up',up);
  popup.style.maxHeight=`${Math.min(preferred,up?above:below)}px`;
}
function positionBackupPopup() { positionComboPopup(byId('edit-backup-search'),byId('backup-popup')); }
function positionOpenCombos() {
  if(!byId('backup-popup').hidden)positionBackupPopup();
  if(!byId('epg-results').hidden)positionComboPopup(byId('edit-guide'),byId('epg-results'));
}
function showBackupPicker() {
  if(backupIDs.length>=10)return;
  byId('backup-popup').hidden=false;
  byId('edit-backup-search').setAttribute('aria-expanded','true');
  renderBackupPicker();
}
function renderBackupPicker() {
  const input=byId('edit-backup-search'),list=byId('backup-results'),popup=byId('backup-popup');
  input.disabled=backupIDs.length>=10;
  const blocked=new Set([...editTargets,...backupIDs]);
  const term=normalize(input.value.trim());
  const results=channels.filter(ch=>ch.kind&&!blocked.has(ch.id)&&(!term||normalize(`${ch.name} ${ch.originalName} ${ch.group} ${ch.number}`).includes(term)));
  backupFocus=-1;input.removeAttribute('aria-activedescendant');
  const makeButton=(label,fn)=>{const b=element('button',label);b.type='button';b.onclick=fn;return b;};
  const changed=()=>{editedFields.add('backups');renderBackupPicker();};
  list.replaceChildren(...results.map((ch,i)=>{
    const item=element('div');item.id=`backup-result-${i}`;item.setAttribute('role','option');item.setAttribute('aria-selected','false');
    item.append(backupNameNode(ch,ch.id));item.onmousedown=e=>e.preventDefault();
    item.onclick=()=>{if(backupIDs.length>=10)return;backupIDs.push(ch.id);closeBackupPicker();changed();};return item;
  }));
  if(!results.length)list.append(element('p',tr("Žádné odpovídající kanály."),'muted backup-no-results'));
  popup.scrollTop=0;
  if(!popup.hidden)positionBackupPopup();
  if(input.disabled&&!popup.hidden)closeBackupPicker();
  byId('edit-backup-list').replaceChildren(...backupIDs.map((id,i)=>{
    const row=element('li');row.append(backupNameNode(channels.find(ch=>ch.id===id),id));
    const up=makeButton('↑',()=>{[backupIDs[i-1],backupIDs[i]]=[backupIDs[i],backupIDs[i-1]];changed();});up.disabled=i===0;up.title=tr("Posunout nahoru");
    const down=makeButton('↓',()=>{[backupIDs[i+1],backupIDs[i]]=[backupIDs[i],backupIDs[i+1]];changed();});down.disabled=i===backupIDs.length-1;down.title=tr("Posunout dolů");
    row.append(up,down,makeButton(tr("Odebrat"),()=>{backupIDs.splice(i,1);changed();}));return row;
  }));
}
byId('edit-backup-search').onfocus=showBackupPicker;
byId('edit-backup-search').onclick=()=>{if(byId('backup-popup').hidden)showBackupPicker();};
byId('edit-backup-search').oninput=showBackupPicker;
window.addEventListener('resize',positionOpenCombos);
byId('editor').querySelector('.editor-body').addEventListener('scroll',positionOpenCombos,{passive:true});
// A scrollbar click may temporarily blur the input. Close on an outside click
// or keyboard focus moving elsewhere, not on scrollbar interaction.
for(const [input,popup,close] of [[byId('edit-backup-search'),byId('backup-popup'),closeBackupPicker],[byId('edit-guide'),byId('epg-results'),closeGuideOptions]]) {
  const combo=input.closest('.combo');
  combo.addEventListener('focusout',e=>{if(e.relatedTarget && !combo.contains(e.relatedTarget))close();});
  document.addEventListener('pointerdown',e=>{if(!popup.hidden&&!combo.contains(e.target))close();});
}
byId('edit-backup-search').onkeydown=event=>{
  const popup=byId('backup-popup'),list=byId('backup-results');
  if(event.key==='Escape'&&!popup.hidden){event.preventDefault();event.stopPropagation();closeBackupPicker();return;}
  if(event.key==='Enter'){event.preventDefault();if(!popup.hidden&&backupFocus>=0)list.querySelectorAll('[role=option]')[backupFocus]?.click();return;}
  if(!['ArrowDown','ArrowUp'].includes(event.key))return;
  event.preventDefault();if(popup.hidden)showBackupPicker();
  const options=[...list.querySelectorAll('[role=option]')];if(!options.length)return;
  backupFocus=Math.max(0,Math.min(options.length-1,backupFocus+(event.key==='ArrowDown'?1:-1)));
  options.forEach((item,i)=>item.setAttribute('aria-selected',String(i===backupFocus)));
  event.currentTarget.setAttribute('aria-activedescendant',options[backupFocus].id);
  options[backupFocus].scrollIntoView({block:'nearest'});
};
function checkLogo() {
  const version = ++logoCheckVersion;
  clearTimeout(logoCheckTimer);
  const input = byId('edit-logo');
  const status = byId('logo-status');
  const value = input.value.trim() || editing?.originalLogo || editing?.match.icon || '';
  const hidden = byId('edit-no-logo').checked;
  input.disabled = hidden;
  status.hidden = !value || hidden;
  if (status.hidden) return;
  const update = (icon, label) => {
    if (version !== logoCheckVersion) return;
    status.replaceChildren(icon);
    status.title = label;
    status.setAttribute('aria-label', label);
  };
  if (!/^https?:\/\//i.test(value) || !input.validity.valid) {
    update('✕', tr("Zadejte platnou adresu loga HTTP nebo HTTPS."));
    return;
  }
  update('…', tr("Ověřuji dostupnost loga."));
  logoCheckTimer = setTimeout(() => {
    const image = new Image();
    const finish = (available) => {
      clearTimeout(timeout);
      image.onload = image.onerror = null;
      image.alt = tr("Náhled loga");
      if (available) update(image, tr("Logo je dostupné."));
      else update('✕', tr("Logo se nepodařilo načíst."));
    };
    const timeout = setTimeout(() => finish(false), 5000);
    image.onload = () => finish(true);
    image.onerror = () => finish(false);
    image.src = value;
  }, 250);
}

function closeGuideOptions() {
  guideRequest += 1;
  clearTimeout(guideTimer);
  const input = byId('edit-guide');
  input.value = guideLabel;
  input.setAttribute('aria-expanded', 'false');
  input.removeAttribute('aria-activedescendant');
  byId('epg-results').hidden = true;
  epgFocus = -1;
}

async function loadGuideOptions(search = '') {
  const index = ++guideRequest;
  const query = new URLSearchParams({q: search, include: selectedGuide, source: byId('edit-guide-source').value});
  try {
    const options = await api(`epg-options?${query}`);
    if (index !== guideRequest || !byId('editor').open) return;
    const list = byId('epg-results');
    const matches = [{key: '', label: autoGuide}, {key: '-', label: noGuide}];
    for (const item of options) {
      matches.push({key: item.key, label: item.name, subtitle: `${guideSourceLabel(item)} · ID: ${item.id}`});
    }
    list.replaceChildren(...matches.map(({key, label, subtitle}, i) => {
      const item = element('div');
      const block = element('div', '', 'backup-name');
      const name = element('strong', label); name.title = label; block.append(name);
      if (subtitle) { const sub = element('span', subtitle, 'muted backup-original'); sub.title = subtitle; block.append(sub); }
      item.append(block);
      item.id = `epg-result-${i}`;
      item.setAttribute('role', 'option');
      item.setAttribute('aria-selected', String(key === selectedGuide));
      item.onmousedown = (event) => event.preventDefault();
      item.onclick = () => { selectedGuide = key; guideLabel = label; editedFields.add('epg'); closeGuideOptions(); };
      return item;
    }));
    list.hidden = false;
    list.scrollTop = 0;
    positionComboPopup(byId('edit-guide'),list);
    epgFocus = -1;
    byId('edit-guide').setAttribute('aria-expanded', 'true');
    byId('edit-guide').removeAttribute('aria-activedescendant');
  } catch (error) {
    if (index === guideRequest) byId('edit-match').textContent = error.message;
  }
}

async function loadBackups() {
  const list = byId('backup-list');
  const backups = await api('backups');
  list.replaceChildren();
  if (!backups.length) list.append(element('p', tr("Na serveru zatím není uložená žádná záloha."), 'muted'));
  for (const item of backups) {
    const row = element('div', '', 'backup-item');
    const type = item.name.endsWith('pred-obnovou.zip') ? tr("Před obnovou") : tr("Automatická");
    const link = element('a', tr("Stáhnout"), 'button');
    link.href = `/api/backup?name=${encodeURIComponent(item.name)}`;
    link.download = item.name;
    row.append(element('span', `${date(item.time)} · ${type}`), link);
    list.append(row);
  }
}

async function loadPlaybackLog() {
  const entries = await api('playback-log');
  const rows = document.createDocumentFragment();
  const eventTime = new Intl.DateTimeFormat(uiLocale, {dateStyle: 'short', timeStyle: 'medium'});
  for (const entry of entries) {
    const row = element('tr');
    const mode = element('td', trDiagnostic(entry.mode) + (entry.mode === 'FFmpeg' && entry.height ? (entry.height < 0 ? tr(" · původní rozlišení") : tr(" · až {0}p", entry.height)) : ''));
    if (entry.mode === 'FFmpeg') {
      const encoder = {software:'Software (libx264)',vaapi:'VAAPI (h264_vaapi)',qsv:'Intel QSV (h264_qsv)'}[entry.encoder];
      mode.append(element('div', encoder || tr("Enkodér nezaznamenán"), 'muted playback-encoder'));
    }
    mode.append(element('div', trDiagnostic(entry.client), 'muted'));
    const details = element('td');
    if (entry.level === 'error') details.append(element('span', tr("Chyba"), 'tag tag-broken'));
    if (entry.level === 'warning') details.append(element('span', tr("Upozornění"), 'tag'));
    details.append(document.createTextNode(trDiagnostic(entry.message)));
    row.append(element('td', eventTime.format(new Date(entry.time))), element('td', entry.channel || '—'), mode, details);
    rows.append(row);
  }
  byId('playback-log-rows').replaceChildren(rows);
  byId('playback-log-list').hidden = entries.length === 0;
  const empty = byId('playback-log-empty');
  empty.textContent = tr("Zatím žádné události přehrávání.");
  empty.hidden = entries.length !== 0;
}

byId('reload-playback-log').onclick = () => busy(byId('reload-playback-log'), tr("Načítám…"), loadPlaybackLog);
byId('clear-playback-log').onclick = () => {
  if (!window.confirm(tr("Smazat logy přehrávání z disku?"))) return;
  busy(byId('clear-playback-log'), tr("Čistím…"), async () => {
    await api('playback-log', 'DELETE');
    await loadPlaybackLog();
    notice(tr("Logy přehrávání byly smazány."));
  });
};

async function loadEPGLog() {
  const entries = await api('epg-log');
  const rows = document.createDocumentFragment();
  const eventTime = new Intl.DateTimeFormat(uiLocale, {dateStyle: 'short', timeStyle: 'medium'});
  const labels = {info: tr("Průběh"), success: tr("Úspěch"), warning: tr("Upozornění"), error: tr("Chyba")};
  for (const entry of entries) {
    const row = element('tr');
    const status = element('td');
    status.append(element('span', labels[entry.level] || entry.level, entry.level === 'error' ? 'tag tag-broken' : `tag epg-${entry.level}`));
    row.append(element('td', eventTime.format(new Date(entry.time))), element('td', trDiagnostic(entry.trigger)), status, element('td', trDiagnostic(entry.message)));
    rows.append(row);
  }
  byId('epg-log-rows').replaceChildren(rows);
  byId('epg-log-list').hidden = entries.length === 0;
  const empty = byId('epg-log-empty');
  empty.textContent = tr("Zatím žádné události EPG grabberu.");
  empty.hidden = entries.length !== 0;
}
byId('reload-epg-log').onclick = () => busy(byId('reload-epg-log'), tr("Načítám…"), loadEPGLog);
byId('clear-epg-log').onclick = () => {
  if (!window.confirm(tr("Smazat logy EPG grabberu z disku?"))) return;
  busy(byId('clear-epg-log'), tr("Čistím…"), async () => {
    await api('epg-log', 'DELETE');
    await loadEPGLog();
    notice(tr("Logy EPG grabberu byly smazány."));
  });
};

document.querySelectorAll('[data-view]').forEach((button) => {
  button.onclick = () => { notice(); showView(button.dataset.view); };
});
document.querySelectorAll('[data-copy]').forEach((button) => {
  button.onclick = async () => {
    const input = byId(button.dataset.copy);
    try {
      if (navigator.clipboard) await navigator.clipboard.writeText(input.value);
      else {
        input.select();
        if (!document.execCommand('copy')) throw new Error('copy');
      }
      notice(tr("Adresa je zkopírovaná."));
    } catch {
      input.focus();
      input.select();
      notice(tr("Adresa je označená, zkopírujte ji ručně."));
    }
  };
});

byId('login-form').onsubmit = (event) => {
  event.preventDefault();
  busy(byId('login'), tr("Ověřuji…"), async () => {
    await api('login', 'POST', {password: byId('password').value, setup});
    byId('password').value = '';
    notice();
    await startAdmin();
  });
};
function resetAccountForms() {
  byId('password-change-form').reset();
  byId('recovery-code-form').reset();
  byId('recovery-output').value='';
  byId('recovery-result').hidden=true;
  byId('account-status').hidden=true;
}
function accountStatus(message, error=false){
  const node=byId('account-status');node.textContent=message;node.classList.toggle('error',error);node.hidden=false;
}
function passwordMatches(password, confirmation){
  if(password!==confirmation)throw new Error(tr('hesla se neshodují'));
}
async function returnToLogin(message){
  state=undefined;channels=[];
  showAuth(false);notice(message);
}
byId('password-change-form').onsubmit = event=>{
  event.preventDefault();
  busy(byId('change-password'),tr('Ukládám…'),async()=>{
    const password=byId('new-password').value,confirm=byId('confirm-password').value;
    passwordMatches(password,confirm);
    await api('password','POST',{current:byId('current-password').value,password,confirm});
    await returnToLogin(tr('Heslo bylo změněno. Přihlaste se novým heslem.'));
  },error=>accountStatus(error.message,true));
};
byId('recovery-code-form').onsubmit=event=>{
  event.preventDefault();
  busy(byId('generate-recovery'),tr('Ověřuji…'),async()=>{
    byId('recovery-output').value='';byId('recovery-result').hidden=true;
    const result=await api('recovery-code','POST',{current:byId('recovery-current').value});
    byId('recovery-current').value='';byId('recovery-output').value=result.code;byId('recovery-result').hidden=false;
    accountStatus(tr('Obnovovací kód byl vytvořen.'));
  },error=>accountStatus(error.message,true));
};
byId('recover-form').onsubmit=event=>{
  event.preventDefault();
  busy(byId('recover-submit'),tr('Ukládám…'),async()=>{
    const password=byId('recover-password').value,confirm=byId('recover-confirm').value;
    passwordMatches(password,confirm);
    await api('recover-password','POST',{code:byId('recover-code').value,password,confirm});
    await returnToLogin(tr('Heslo bylo obnoveno. Přihlaste se novým heslem.'));
  });
};
byId('logout').onclick = async () => {
  const button=byId('logout');button.disabled=true;
  try {await stopWatching();await api('logout','POST');await returnToLogin('');}
  catch(error){notice(error.message,true);}
  finally{button.disabled=false;}
};
byId('add-guide').onclick = () => addGuide().focus();
byId('reload-seznam').onclick = () => reloadSource(byId('reload-seznam'), 'seznam');
for (const id of ['seznam-enabled','seznam-days','seznam-api-key']) byId(id).oninput=renderSourceStatuses;
for(const prefix of Object.keys(scheduleHourIds)) {
  byId(`${prefix}-schedule-mode`).onchange=()=>{renderScheduleMode(prefix);renderSourceStatuses();};
  for(const id of [scheduleHourIds[prefix],...['days','hour','weekday'].map(k=>`${prefix}-calendar-${k}`)]) byId(id).oninput=renderSourceStatuses;
}
byId('ffmpeg-encoder').onchange=()=>{renderFFmpegControls();if(byId('ffmpeg-encoder').value!=='software')scanFFmpegDevices();};
byId('ffmpeg-device').onchange=()=>{byId('ffmpeg-test-result').hidden=true;};
byId('scan-ffmpeg-devices').onclick=()=>busy(byId('scan-ffmpeg-devices'),tr("Načítám…"),scanFFmpegDevices);
byId('test-ffmpeg-device').onclick=()=>busy(byId('test-ffmpeg-device'),tr("Ověřuji…"),async()=>{
  const encoder=byId('ffmpeg-encoder').value,device=byId('ffmpeg-device').value;
  const result=await api('ffmpeg-test','POST',{encoder,device});
  if(encoder!==byId('ffmpeg-encoder').value||device!==byId('ffmpeg-device').value)return;
  const node=byId('ffmpeg-test-result');node.hidden=false;node.classList.toggle('error',!result.ok);
  node.textContent=result.ok?tr("Test enkodéru úspěšný: {0}",result.device):tr("Test enkodéru selhal: {0}",result.error||'—');
  if(!result.ok&&ffmpegPermissionDenied(result.error))node.textContent+='\n'+ffmpegPermissionHint();
});
// Poll server schedules and progress while Sources is open; preserve unsaved settings.
let sourcePoll=false;
setInterval(async()=>{
  if(!state||activeView!=='sources'||reloadPending||sourcePoll)return;
  sourcePoll=true;const original=state;
  try{
    const fresh=await api('state');if(state!==original||activeView!=='sources')return;
    const changed=fresh.seznamStatus.updated!==state.seznamStatus.updated || fresh.playlist.updated!==state.playlist.updated || JSON.stringify(fresh.guides)!==JSON.stringify(state.guides);
    for(const k of ['seznamProgress','seznamStatus','seznamRunning','lastSeznamAttempt','refreshSchedules','nasTimezone','playlist','guides'])state[k]=fresh[k];
    renderSourceStatuses();
    if(changed){channels=await api('channels');renderChannels();}
  }catch(_){}finally{sourcePoll=false;}
},3000);
byId('reload-playlist').onclick = () => reloadSource(byId('reload-playlist'), 'playlist');
byId('playlist-url').oninput = renderSourceStatuses;
byId('direct-playback').onchange = renderQualityHint;
byId('web-transcode').onchange = renderQualityHint;
byId('settings-form').onsubmit = (event) => {
  event.preventDefault();
  busy(byId('save-settings'), tr("Ukládám…"), async () => {
    await api('settings', 'PUT', formSettings());
    await load();
    notice(tr("Nastavení je uložené. Zdroje můžete načíst jednotlivě."));
  });
};
byId('backup-settings').onsubmit = (event) => {
  event.preventDefault();
  busy(event.submitter, tr("Ukládám…"), async () => {
    await api('settings', 'PUT', {...state.settings, backupDaily: byId('backup-daily').checked, backupKeep: Number(byId('backup-keep').value)});
    state = await api('state');
    notice(tr("Nastavení záloh je uložené."));
  });
};
byId('restore-form').onsubmit = (event) => {
  event.preventDefault();
  if (!window.confirm(tr("Nahradit stávající zdroje a úpravy kanálů obsahem této zálohy?"))) return;
  busy(byId('restore'), tr("Obnovuji…"), async () => {
    await api('restore', 'POST', byId('restore-file').files[0]);
    byId('restore-form').reset();
    await load();
    await loadBackups();
    const reloaded = await refresh();
    if (reloaded) notice(tr("Záloha je obnovená a zdroje jsou načtené."));
  });
};

for (const id of ['channel-search', 'channel-group', 'channel-status']) {
  byId(id).addEventListener('input', renderRows);
}
byId('renumber-form').onsubmit = (event) => {
  event.preventDefault();
  busy(byId('renumber'), tr("Přečíslovávám…"), async () => {
    const {count} = await api('channels/renumber', 'POST', {start: Number(byId('renumber-start').value)});
    channels = await api('channels');
    renderChannels();
    notice(count ? tr("Přečíslováno kanálů: {0}.", count) : tr("Od tohoto čísla nejsou žádné kanály."));
  });
};
byId('show-stream-urls').onclick = (event) => {
  streamURLsVisible = !streamURLsVisible;
  event.currentTarget.setAttribute('aria-pressed', String(streamURLsVisible));
  event.currentTarget.textContent = streamURLsVisible ? tr("Skrýt URL streamů") : tr("Zobrazit URL streamů");
  renderRows();
};
function rewriteCount() {
  const from = byId('rewrite-from').value.trim();
  const isURL = /^https?:\/\//i.test(from);
  const count = from ? channels.filter((ch) => isURL ? ch.streamUrl?.startsWith(from) : streamHostname(ch.streamUrl) === from.toLowerCase()).length : 0;
  byId('rewrite-count').textContent = from ? tr("Odpovídající streamy: {0}", count) : '';
}
function streamHostname(address) {
  try {
    const url = new URL(address);
    if (url.protocol === 'http:' || url.protocol === 'https:') return url.hostname.replace(/\.$/, '');
  } catch { /* A missing URL has no host. */ }
  return '';
}
for (const button of document.querySelectorAll('[data-open-rewrite]')) button.onclick = () => {
  byId('rewrite-form').reset();
  byId('rewrite-error').hidden = true;
  const hosts = new Set(channels.map((ch) => streamHostname(ch.streamUrl)).filter(Boolean));
  if (hosts.size === 1) byId('rewrite-from').value = hosts.values().next().value;
  rewriteCount();
  byId('rewrite-streams').showModal();
};
byId('rewrite-from').oninput = rewriteCount;
byId('close-rewrite').onclick = () => byId('rewrite-streams').close();
byId('rewrite-form').onsubmit = (event) => {
  event.preventDefault();
  if (byId('rewrite-apply').disabled) return;
  busy(byId('rewrite-apply'), tr("Přepisuji…"), async () => {
    const {count} = await api('channels/stream-urls', 'POST', {from: byId('rewrite-from').value.trim(), to: byId('rewrite-to').value.trim()});
    channels = await api('channels');
    renderChannels();
    byId('rewrite-streams').close();
    notice(count ? tr("Přepsáno adres streamů: {0}.", count) : tr("Zadané doméně nebo začátku URL neodpovídá žádný stream."));
  }, (error) => {
    const label = byId('rewrite-error');
    label.textContent = error.message;
    label.hidden = false;
  });
};
byId('batch-toggle').onclick = () => {
  batchMode = !batchMode;
  if (!batchMode) selectedChannels.clear();
  renderRows();
};
byId('select-channels').onchange = (event) => {
  for (const channel of filteredChannels()) {
    if (event.target.checked) selectedChannels.add(channel.id);
    else selectedChannels.delete(channel.id);
  }
  renderSelection();
};
byId('batch-edit').onclick = () => {
  const first = channels.find((ch) => selectedChannels.has(ch.id));
  if (first) editChannel(first);
};
byId('batch-hide').onclick = () => setSelectedVisibility(true);
byId('batch-show').onclick = () => setSelectedVisibility(false);
byId('batch-clear').onclick = () => { selectedChannels.clear(); renderSelection(); };
byId('close-editor').onclick = () => { if (!editorSaving) byId('editor').close(); };
byId('edit-preview').onclick = () => { if (editing?.kind) openPreview(editing); };
byId('editor').addEventListener('close', () => {
  closeGuideOptions();
  closeBackupPicker();
  logoCheckVersion++;
  clearTimeout(logoCheckTimer);
});
byId('editor').addEventListener('cancel', (event) => { if (editorSaving) event.preventDefault(); });
byId('edit-guide-source').onchange = () => {
  closeGuideOptions();
  byId('edit-guide').focus();
};
byId('edit-guide').onfocus = () => {
  byId('edit-guide').select();
  loadGuideOptions();
};
byId('edit-guide').onclick = () => { if (byId('epg-results').hidden) loadGuideOptions(); };
byId('edit-guide').oninput = () => {
  clearTimeout(guideTimer);
  guideRequest += 1;
  guideTimer = setTimeout(() => loadGuideOptions(byId('edit-guide').value), 160);
};
byId('edit-guide').onkeydown = (event) => {
  const list = byId('epg-results');
  if (event.key === 'Escape' && !list.hidden) {
    event.preventDefault();
    event.stopPropagation();
    closeGuideOptions();
  }
  if (event.key === 'Enter') {
    event.preventDefault();
    if (!list.hidden && epgFocus >= 0) list.children[epgFocus].click();
  }
  if (['ArrowDown', 'ArrowUp'].includes(event.key)) {
    event.preventDefault();
    if (list.hidden) { loadGuideOptions(); return; }
    epgFocus = Math.min(list.children.length - 1, Math.max(0, epgFocus + (event.key === 'ArrowDown' ? 1 : -1)));
    const current = list.children[epgFocus];
    Array.from(list.children).forEach((item) => item.setAttribute('aria-selected', String(item === current)));
    byId('edit-guide').setAttribute('aria-activedescendant', current.id);
    current.scrollIntoView({block: 'nearest'});
  }
};
for (const field of ['name', 'group', 'number', 'logo', 'quality', 'hidden', 'broken', 'note']) {
  byId(`edit-${field}`).addEventListener('input', () => editedFields.add(field));
}
byId('edit-logo').addEventListener('input', checkLogo);
byId('edit-no-logo').onchange = () => { editedFields.add('noLogo'); checkLogo(); };
byId('edit-reset').onclick = () => {
  for (const field of ['name', 'group', 'number', 'logo', 'quality']) {
    byId(`edit-${field}`).value = '';
    editedFields.add(field);
  }
  backupIDs=[]; editedFields.add('backups'); renderBackupPicker();
  byId('edit-no-logo').checked = false;
  selectedGuide = '';
  guideLabel = autoGuide;
  editedFields.add('epg');
  editedFields.add('noLogo');
  resetNumbering = true;
  closeGuideOptions();
  checkLogo();
};
async function saveEditor() {
  if (!editing || editorSaving) return;
  const fields = {
    name: byId('edit-name').value.trim(), group: byId('edit-group').value.trim(), logo: byId('edit-logo').value.trim(),
    number: Number(byId('edit-number').value), hidden: byId('edit-hidden').checked, noLogo: byId('edit-no-logo').checked,
    broken: byId('edit-broken').checked, note: byId('edit-note').value.trim(),
    epg: selectedGuide, backups: backupIDs.join(','), quality: byId('edit-quality').value,
  };
  const ids = editTargets;
  const batch = ids.length > 1;
  const previous = {...editing.edit, noLogo: Boolean(editing.edit.noLogo), backups: channelBackupIDs(editing).join(','), quality: editing.edit.quality || ''};
  if (fields.noLogo) delete fields.logo;
  const patch = Object.fromEntries(Object.entries(fields).filter(([key, value]) => batch ? editedFields.has(key) : value !== previous[key]));
  if (resetNumbering && (batch || previous.order || previous.position)) patch.resetNumbering = true;
  if (Object.keys(patch).length === 0) {
    byId('editor').close();
    return;
  }
  if (!byId('edit-form').reportValidity()) return;
  editorSaving = true;
  byId('editor-error').hidden = true;
  await busy(byId('save-edit'), tr("Ukládám…"), async () => {
    await changeChannels(ids, patch);
    byId('editor').close();
    renderChannels();
    notice(batch ? tr("Upraveno kanálů: {0}.", ids.length) : tr("Kanál je uložený."));
  }, (error) => {
    const label = byId('editor-error');
    label.textContent = error.message;
    label.hidden = false;
  });
  editorSaving = false;
}
byId('edit-form').onsubmit = (event) => {
  event.preventDefault();
  saveEditor();
};

// Preferences stay local to the browser, including standalone /watch.
function localChoice(key, fallback) {try{return localStorage.getItem(key)||fallback;}catch{return fallback;}}
function storeChoice(key,value){try{localStorage.setItem(key,value);}catch{}}
const themeChoice=byId('theme-choice'), topThemeChoice=byId('top-theme-choice'), accentChoice=byId('accent-choice');
const darkPreference=window.matchMedia('(prefers-color-scheme: dark)');
function applyTheme(){topThemeChoice.value=themeChoice.value;document.documentElement.dataset.theme=themeChoice.value==='auto'?(darkPreference.matches?'dark':'light'):themeChoice.value;document.documentElement.dataset.accent=accentChoice.value;}
themeChoice.value=localChoice('ladimtv-theme','light');if(!themeChoice.value)themeChoice.value='light';
accentChoice.value=localChoice('ladimtv-accent','teal');if(!accentChoice.value)accentChoice.value='teal';
themeChoice.onchange=()=>{storeChoice('ladimtv-theme',themeChoice.value);applyTheme();};
topThemeChoice.onchange=()=>{themeChoice.value=topThemeChoice.value;themeChoice.onchange();};
accentChoice.onchange=()=>{storeChoice('ladimtv-accent',accentChoice.value);applyTheme();};
darkPreference.addEventListener?.('change',applyTheme);applyTheme();
const opacityChoice=byId('watch-opacity');opacityChoice.value=localChoice('ladimtv-opacity','95');
function applyWatchOpacity(){byId('watch-screen').style.setProperty('--watch-opacity',String(Number(opacityChoice.value)/100));storeChoice('ladimtv-opacity',opacityChoice.value);}
opacityChoice.oninput=applyWatchOpacity;applyWatchOpacity();
