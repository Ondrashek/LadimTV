'use strict';

const guideElement = id => document.getElementById(id);
const guideDay = guideElement('guide-day');
const guideSearch = guideElement('guide-search');
const guideChannels = guideElement('guide-channels');
const guideSchedule = guideElement('guide-schedule');
const guideControls = guideElement('guide-controls');
const guideAuth = guideElement('guide-auth');
const guideLogin = guideElement('guide-login');
const guidePin = guideElement('guide-pin');
const guideStatus = guideElement('guide-status');
const guideLoading = guideElement('guide-loading');
const guideAdmin = guideElement('guide-admin');
const guideRetry = guideElement('guide-retry');
const guideDetail = guideElement('guide-detail');
const guideDayFormat = new Intl.DateTimeFormat(uiLocale, {weekday: 'long', day: 'numeric', month: 'long'});
const guideTimeFormat = new Intl.DateTimeFormat(uiLocale, {hour: '2-digit', minute: '2-digit'});
let guideCards = [];
let guideRequest;
let guideToday;

function guideNode(tag, text = '', className = '') {
  const node = document.createElement(tag);
  node.textContent = text;
  node.className = className;
  return node;
}

function guideDayValue(day) {
  const month = String(day.getMonth() + 1).padStart(2, '0');
  const date = String(day.getDate()).padStart(2, '0');
  return `${day.getFullYear()}-${month}-${date}`;
}

function guideOffsetDay(day, offset) {
  const shifted = new Date(day);
  shifted.setDate(shifted.getDate() + offset);
  return shifted;
}

function updateGuideDates() {
  const now = new Date();
  const followToday = !guideDay.value || guideDay.value === guideToday;
  guideToday = guideDayValue(now);
  guideDay.min = guideDayValue(guideOffsetDay(now, -7));
  guideDay.max = guideDayValue(guideOffsetDay(now, 14));
  if (followToday) guideDay.value = guideToday;
  if (guideDay.value < guideDay.min) guideDay.value = guideDay.min;
  if (guideDay.value > guideDay.max) guideDay.value = guideDay.max;
  guideElement('guide-previous').disabled = guideDay.value <= guideDay.min;
  guideElement('guide-next').disabled = guideDay.value >= guideDay.max;
  guideElement('guide-today').disabled = guideDay.value === guideToday;
}

async function guideAPI(path, options) {
  const response = await fetch(`/api/${path}`, options);
  if (response.status === 204) return;
  const data = await response.json();
  if (!response.ok) {
    throw Object.assign(new Error(trDiagnostic(data.error)), {status: response.status});
  }
  return data;
}

function showGuideError(message = '') {
  const error = guideElement('guide-error');
  error.textContent = message;
  error.hidden = !message;
}

function showGuideSkeleton() {
  const template = guideElement('guide-skeleton');
  const placeholders = document.createDocumentFragment();
  for (let count = 0; count < 6; count++) {
    const card = template.content.cloneNode(true);
    card.querySelector('.guide-highlights').hidden = guideDay.value !== guideToday;
    placeholders.append(card);
  }
  guideChannels.setAttribute('aria-busy', 'true');
  guideChannels.replaceChildren(placeholders);
  guideLoading.textContent = tr('Načítám TV program…');
  guideSchedule.hidden = false;
}

function showGuideLogin() {
  guideChannels.replaceChildren();
  guideSchedule.hidden = true;
  guideControls.inert = true;
  guideAdmin.hidden = true;
  guideRetry.hidden = true;
  guideStatus.textContent = '';
  guideAuth.hidden = false;
  guideLogin.reset();
}

async function loadGuide() {
  guideRequest?.abort();
  const request = new AbortController();
  guideRequest = request;
  updateGuideDates();
  const day = new Date(`${guideDay.value}T00:00:00`);
  const nextDay = new Date(day.getFullYear(), day.getMonth(), day.getDate() + 1);
  const query = new URLSearchParams({from: day.getTime() / 1000, to: nextDay.getTime() / 1000});
  guideElement('guide-day-title').textContent = guideDayFormat.format(day);
  guideDetail.close();
  guideCards = [];
  guideAuth.hidden = true;
  showGuideError();
  guideRetry.hidden = true;
  guideStatus.textContent = '';
  showGuideSkeleton();
  try {
    const options = {signal: request.signal};
    const [channels, session] = await Promise.all([
      guideAPI(`guide?${query}`, options),
      guideAPI('session', options),
    ]);
    if (request.signal.aborted) return;
    guideControls.inert = false;
    guideAdmin.hidden = !session.authenticated;
    guideCards = channels.map(renderGuideCard);
    guideChannels.replaceChildren(...guideCards.map(card => card.node));
    filterGuideCards();
  } catch (error) {
    if (request.signal.aborted) return;
    if (error.status === 401) {
      showGuideLogin();
    } else {
      guideChannels.replaceChildren();
      guideSchedule.hidden = guideControls.inert;
      showGuideError(tr('Program se nepodařilo načíst'));
      guideRetry.hidden = false;
    }
  } finally {
    if (guideRequest === request) {
      guideLoading.textContent = '';
      guideChannels.removeAttribute('aria-busy');
      guideRequest = undefined;
    }
  }
}

function guideSearchKey(value) {
  return value.toLocaleLowerCase(uiLocale).normalize('NFD').replace(/\p{M}/gu, '');
}

function filterGuideCards() {
  const query = guideSearchKey(guideSearch.value.trim());
  let visible = false;
  for (const card of guideCards) {
    card.node.hidden = !card.searchKey.includes(query);
    visible ||= !card.node.hidden;
  }
  if (guideCards.length) {
    guideStatus.textContent = visible ? '' : tr('Žádný kanál neodpovídá hledání.');
  } else {
    guideStatus.textContent = tr('V playlistu nejsou žádné aktivní kanály.');
  }
}

function guideShowTime(show) {
  const start = guideTimeFormat.format(show.startAt);
  return show.stopAt ? `${start}–${guideTimeFormat.format(show.stopAt)}` : start;
}

function guideShowButton(channel, show) {
  const button = guideNode('button', show.title, 'guide-show-link');
  button.type = 'button';
  button.addEventListener('click', () => {
    guideElement('guide-detail-station').textContent = channel.name;
    guideElement('guide-detail-title').textContent = show.title;
    guideElement('guide-detail-time').textContent = [guideShowTime(show), show.category].filter(Boolean).join(' · ');
    guideElement('guide-detail-description').textContent = show.description || tr('Tento pořad v XMLTV nemá popis.');
    guideDetail.showModal();
  });
  return button;
}

function guideHighlights(container, channel, shows) {
  const highlights = [tr('Právě běží'), tr('Následuje')].map(label => {
    const block = guideNode('div', '', 'guide-highlight');
    block.append(guideNode('p', label, 'guide-highlight-label'));
    const content = guideNode('div');
    block.append(content);
    container.append(block);
    return {block, content, show: undefined};
  });
  const progress = guideNode('progress');
  progress.max = 100;
  progress.setAttribute('aria-label', tr('Průběh pořadu'));
  return now => {
    const current = shows.findLast(show => show.startAt <= now && show.stopAt > now);
    const next = shows.find(show => show.startAt > now);
    [current, next].forEach((show, index) => {
      const highlight = highlights[index];
      if (highlight.show === show && highlight.content.hasChildNodes()) return;
      highlight.show = show;
      const live = index === 0 && Boolean(show);
      highlight.block.classList.toggle('is-current', live);
      if (show) {
        highlight.content.replaceChildren(guideNode('span', guideShowTime(show), 'guide-time'), guideShowButton(channel, show));
        if (live) highlight.content.append(progress);
      } else {
        highlight.content.replaceChildren(guideNode('span', '—', 'guide-time'));
      }
    });
    if (current) progress.value = 100 * (now - current.startAt) / (current.stopAt - current.startAt);
  };
}

function renderGuideCard(channel) {
  const node = guideNode('article', '', 'card guide-station');
  const header = guideNode('header');
  const fallback = channel.name.slice(0, 2).toLocaleUpperCase(uiLocale);
  const logo = guideNode('span', fallback, 'station-image');
  logo.setAttribute('aria-hidden', 'true');
  if (/^https?:\/\//i.test(channel.logo || '')) {
    const image = guideNode('img');
    image.alt = '';
    image.loading = 'lazy';
    image.addEventListener('error', () => { logo.textContent = fallback; }, {once: true});
    image.src = channel.logo;
    logo.replaceChildren(image);
  }
  const title = guideNode('div');
  if (channel.number) title.append(guideNode('p', String(channel.number), 'guide-number'));
  title.append(guideNode('h3', channel.name));
  header.append(logo, title);
  node.append(header);

  let update;
  const shows = channel.programmes.map(show => ({
    ...show,
    startAt: Date.parse(show.start),
    stopAt: show.stop && !show.stop.startsWith('0001-') ? Date.parse(show.stop) : 0,
  }));
  if (shows.length) {
    if (guideDay.value === guideToday) {
      const container = guideNode('div', '', 'guide-highlights');
      node.append(container);
      update = guideHighlights(container, channel, shows);
      update(Date.now());
    }
    const full = guideNode('details', '', 'guide-full');
    full.append(guideNode('summary', tr('Program na celý den')));
    const fill = () => {
      if (!full.open) return;
      full.removeEventListener('toggle', fill);
      const list = guideNode('ul');
      for (const show of shows) {
        const row = guideNode('li');
        row.append(guideNode('span', guideShowTime(show), 'guide-time'), guideShowButton(channel, show));
        list.append(row);
      }
      full.append(list);
    };
    full.addEventListener('toggle', fill);
    node.append(full);
  } else {
    node.append(guideNode('p', tr('Pro tento den není program k dispozici.'), 'muted guide-missing'));
  }
  return {node, update, searchKey: guideSearchKey(`${channel.name} ${channel.number || ''}`)};
}

guideLogin.addEventListener('submit', async event => {
  event.preventDefault();
  const button = guideElement('guide-submit');
  button.disabled = true;
  showGuideError();
  try {
    await guideAPI('guide/login', {
      method: 'POST', headers: {'Content-Type': 'application/json', 'X-LadimTV': '1'},
      body: JSON.stringify({pin: guidePin.value}),
    });
    guideLogin.reset();
    await loadGuide();
  } catch (error) {
    showGuideError(error.status ? error.message : tr('Požadavek se nepodařilo dokončit.'));
  } finally {
    button.disabled = false;
  }
});

guideSearch.addEventListener('input', () => {
  if (!guideRequest && guideRetry.hidden) filterGuideCards();
});
guideDay.addEventListener('change', () => {
  if (guideDay.value) loadGuide();
});
for (const [id, offset] of [['guide-previous', -1], ['guide-next', 1]]) {
  guideElement(id).addEventListener('click', () => {
    const day = new Date(`${guideDay.value || guideToday}T00:00:00`);
    guideDay.value = guideDayValue(guideOffsetDay(day, offset));
    loadGuide();
  });
}
guideElement('guide-today').addEventListener('click', () => {
  guideDay.value = guideDayValue(new Date());
  loadGuide();
});
guideRetry.addEventListener('click', loadGuide);

const guideTheme = guideElement('guide-theme');
const guideDark = matchMedia('(prefers-color-scheme: dark)');
function applyGuideTheme() {
  document.documentElement.dataset.theme = guideTheme.value === 'auto' ? (guideDark.matches ? 'dark' : 'light') : guideTheme.value;
}
try {
  const savedTheme = localStorage.getItem('ladimtv-theme');
  if (['light', 'dark', 'auto'].includes(savedTheme)) guideTheme.value = savedTheme;
  document.documentElement.dataset.accent = localStorage.getItem('ladimtv-accent') || '';
} catch {}
guideTheme.addEventListener('change', () => {
  try { localStorage.setItem('ladimtv-theme', guideTheme.value); } catch {}
  applyGuideTheme();
});
guideDark.addEventListener('change', applyGuideTheme);
applyGuideTheme();
document.title = `${tr('TV program')} · LadímTV`;

window.addEventListener('pageshow', event => { if (event.persisted) loadGuide(); });
setInterval(() => {
  if (guideSchedule.hidden) return;
  const selected = guideDay.value;
  updateGuideDates();
  if (guideDay.value !== selected) loadGuide();
  const now = Date.now();
  for (const card of guideCards) card.update?.(now);
}, 30_000);

loadGuide();
