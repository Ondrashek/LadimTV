'use strict';

const halfHour = 30 * 60_000;
const timelineDuration = 8 * halfHour;
const timelineViewport = byId('watch-timeline');
const timelineDate = new Intl.DateTimeFormat(uiLocale, {weekday: 'short', day: 'numeric', month: 'numeric'});
const timelineRows = new Map();
const timelineProgrammes = new Map();
let timelineStart = 0, timelineRequest, timelineFrame, timelineUpdated = 0;
let timelineChannel, timelineSelection, timelinePendingFocus;

function localDay(value) {const d=new Date(value);return `${d.getFullYear()}-${String(d.getMonth()+1).padStart(2,'0')}-${String(d.getDate()).padStart(2,'0')}`;}
function timelineBounds() {const now=Date.now();return [Math.ceil((now-7*86400000)/halfHour)*halfHour,Math.floor((now+14*86400000)/halfHour)*halfHour];}
function resetTimeline(start = Math.floor(Date.now() / halfHour) * halfHour) {
  const [min,max]=timelineBounds();start=Math.min(max,Math.max(min,start));
  const day=byId('timeline-day');day.min=localDay(min);day.max=localDay(max);day.value=localDay(start);
  timelinePendingFocus = undefined;
  timelineRequest?.abort();
  timelineRequest = undefined;
  timelineStart = start;
  timelineUpdated = Date.now();
  timelineProgrammes.clear();
  timelineSelection = undefined;
  byId('timeline-date').textContent = timelineDate.format(start);
  byId('timeline-position').textContent = tr("Časové okno: {0} · {1}–{2}", timelineDate.format(start), showTime.format(start), showTime.format(start+timelineDuration));
  const ticks = [];
  for (let i = 0; i < 8; i++) {
    const tick = element('span', showTime.format(start + i * halfHour));
    tick.style.left = `${i * 12.5}%`;
    ticks.push(tick);
  }
  byId('timeline-hours').replaceChildren(...ticks);
  byId('timeline-previous').disabled = start <= min;
  byId('timeline-next').disabled = start >= max;
  timelineViewport.scrollLeft = 0;
  for (const [id, track] of timelineRows) renderTimelineTrack(id, track);
  updateTimelineClock();
  selectTimelineProgramme(timelineChannel || tunedChannel);
  scheduleTimelineLoad();
}

function updateTimelineClock() {
  const offset = (Date.now() - timelineStart) / timelineDuration;
  timelineViewport.classList.toggle('with-now', offset >= 0 && offset < 1);
  timelineViewport.style.setProperty('--now-position', `${offset * 100}%`);
}

function selectTimelineProgramme(channel, selected) {
  timelineChannel = channel;
  timelineSelection = selected;
  const data = timelineProgrammes.get(channel?.id);
  const reference = Date.now() >= timelineStart && Date.now() < timelineStart + timelineDuration ? Date.now() : timelineStart;
  const current = data?.find((show) => show.from <= reference && (!hasDate(show.stop) || show.to > reference));
  const show = selected || current || data?.find((item) => item.from > reference);
  byId('timeline-channel').textContent = channel ? `${channel.number} · ${channel.name}` : '';
  byId('timeline-programme-title').textContent = show?.title || (channel ? data ? tr("Program není dostupný") : tr("Načítám TV program…") : tr("Vyberte kanál"));
  byId('timeline-programme-time').textContent = show ? [timelineDate.format(Math.max(timelineStart, show.from.getTime())), timeRange(show), show.category].filter(Boolean).join(' · ') : '';
  byId('timeline-programme-description').textContent = show?.description || (show ? tr("Tento pořad v XMLTV nemá popis.") : '');
}

function renderTimelineTrack(id, track) {
  const series = timelineProgrammes.get(id);
  const channel = series?.length ? watchChannels.find((item) => item.id === id) : undefined;
  const end = timelineStart + timelineDuration;
  const cells = [];
  for (const show of series || []) {
    const start = Math.max(timelineStart, show.from.getTime());
    const stop = Math.min(end, hasDate(show.stop) ? show.to.getTime() : show.from.getTime() + halfHour);
    if (stop <= start) continue;
    const cell = element('button', '', 'timeline-show');
    cell.type = 'button';
    cell.style.left = `${100 * (start - timelineStart) / timelineDuration}%`;
    cell.style.width = `${100 * (stop - start) / timelineDuration}%`;
    cell.classList.toggle('on-air', show.from <= Date.now() && stop > Date.now());
    cell.title = `${timeRange(show)} · ${show.title}`;
    cell.setAttribute('aria-label', `${show.title} · ${timeRange(show)}`);
    cell.append(element('strong', show.title), element('span', timeRange(show), 'muted'));
    cell.onfocus = cell.onclick = () => { selectTimelineProgramme(channel, show); revealTimelineCell(cell); };
    cells.push(cell);
  }
  if (!cells.length) {
    const empty=element(series?'button':'span',series ? tr("Program není dostupný") : tr("Načítám TV program…"),'timeline-empty muted');
    if(series){empty.type='button';empty.onfocus=()=>selectTimelineProgramme(watchChannels.find(ch=>ch.id===id));}
    cells.push(empty);
  }
  track.replaceChildren(...cells);
}

function scheduleTimelineLoad() {
  if (timelineFrame || playerMenu !== 'guide' || activeView !== 'watch') return;
  timelineFrame = requestAnimationFrame(() => {
    timelineFrame = undefined;
    loadVisibleTimeline();
  });
}

async function loadVisibleTimeline() {
  if (timelineRequest || playerMenu !== 'guide' || activeView !== 'watch') return;
  const viewport = timelineViewport.getBoundingClientRect();
  const ids = [];
  for (const [id, track] of timelineRows) {
    if (timelineProgrammes.has(id)) continue;
    const box = track.getBoundingClientRect();
    if (box.top > viewport.bottom + 100) break;
    if (box.bottom >= viewport.top - 100) ids.push(id);
    if (ids.length === 24) break;
  }
  // A row selected by the remote must be loaded even before its scroll event arrives.
  const pending = timelinePendingFocus?.id;
  if (pending && timelineRows.has(pending) && !timelineProgrammes.has(pending)) {
    const i=ids.indexOf(pending);if(i>=0)ids.splice(i,1);
    ids.unshift(pending);
    if(ids.length>24)ids.length=24;
  }
  if (!ids.length) return;
  const request = new AbortController();
  timelineRequest = request;
  try {
    const query = new URLSearchParams({ids: ids.join(','), from: String(timelineStart / 1000)});
    const data = await api(`programmes?${query}`, 'GET', undefined, request.signal);
    if (timelineRequest !== request) return;
    for (const id of ids) {
      timelineProgrammes.set(id, (data[id] || []).map(parseProgramme));
      const track = timelineRows.get(id);
      if (track) renderTimelineTrack(id, track);
    }
    if (!timelineSelection && ids.includes(timelineChannel?.id)) selectTimelineProgramme(timelineChannel);
    if (timelinePendingFocus && ids.includes(timelinePendingFocus.id)) {
      const {id, start, anchor, at} = timelinePendingFocus;
      timelinePendingFocus = undefined;
      if (start === timelineStart && document.activeElement === anchor && playerMenu === 'guide' && activeView === 'watch') {
        const cells=[...(timelineRows.get(id)?.querySelectorAll('.timeline-show')||[])];
        const cell=timelineCellAt(cells,at);
        if(cell)focusTimelineCell(cell);
        else focusEmptyTimeline(id,at);
      }
    }
    scheduleTimelineLoad();
  } catch (error) {
    if (error.name !== 'AbortError' && timelineRequest === request) {
      const pending=timelinePendingFocus;
      if (ids.includes(pending?.id)) timelinePendingFocus = undefined;
      for (const id of ids) {
        const failed=element('button', tr("Program se nepodařilo načíst"), 'timeline-empty muted');
        failed.type='button'; failed.onfocus=()=>selectTimelineProgramme(watchChannels.find(ch=>ch.id===id));
        failed.onclick=()=>scheduleTimelineLoad();
        timelineRows.get(id)?.replaceChildren(failed);
      }
      if(pending && ids.includes(pending.id) && document.activeElement===pending.anchor)focusEmptyTimeline(pending.id,pending.at);
    }
  } finally {
    if (timelineRequest === request) {
      timelineRequest = undefined;
      if (timelinePendingFocus) scheduleTimelineLoad();
    }
  }
}

function revealTimelineCell(cell) {
  const viewport=timelineViewport.getBoundingClientRect();
  const station=cell.closest('.timeline-row')?.querySelector('.timeline-station')?.getBoundingClientRect();
  const axis=timelineViewport.querySelector('.timeline-axis')?.getBoundingClientRect();
  const box=cell.getBoundingClientRect();
  const left=Math.max(viewport.left,station?.right||viewport.left)+3;
  const right=viewport.left+timelineViewport.clientWidth-3;
  const top=Math.max(viewport.top,axis?.bottom||viewport.top)+2;
  const bottom=viewport.top+timelineViewport.clientHeight-2;
  // Native scrollIntoView ignores the sticky channel header. Keep the focused
  // programme visibly inside the actual time-grid viewport.
  if(box.left<left)timelineViewport.scrollLeft+=box.left-left;
  else if(box.right>right)timelineViewport.scrollLeft+=Math.min(box.right-right,box.left-left);
  if(box.top<top)timelineViewport.scrollTop+=box.top-top;
  else if(box.bottom>bottom)timelineViewport.scrollTop+=box.bottom-bottom;
}
function focusTimelineCell(cell){cell.focus({preventScroll:true});revealTimelineCell(cell);}
function focusEmptyTimeline(id,at){
  const empty=timelineRows.get(id)?.querySelector('button.timeline-empty');
  if(empty){empty.dataset.edge=at===Infinity?'end':'start';focusTimelineCell(empty);}
}
function timelineCellAt(cells,at) {
  if(at===Infinity)return cells[cells.length-1];
  return cells.find(c=>at!==undefined&&c.offsetLeft<=at&&c.offsetLeft+c.offsetWidth>at)||cells[0];
}
function focusTimelineWhenReady(row, at) {
  const anchor = row.querySelector('.watch-channel');
  if (!anchor) return;
  anchor.focus();
  const id = anchor.dataset.watchChannel;
  const cells=[...row.querySelectorAll('.timeline-show')];
  const cell=timelineCellAt(cells,at);
  if (cell) { focusTimelineCell(cell); return; }
  if (timelineProgrammes.has(id)) { focusEmptyTimeline(id,at); return; }
  if (!timelineProgrammes.has(id)) {
    timelinePendingFocus = {id, start: timelineStart, anchor, at};
    scheduleTimelineLoad();
  }
}

function navigateTimeline(current, dx, dy) {
  const row = current?.closest('.watch-channels .timeline-row');
  if (!row) return false;
  if (dy) timelinePendingFocus = undefined;
  else if (timelinePendingFocus?.anchor === current) return true;
  let target;
  if (dy) {
    const next = dy > 0 ? row.nextElementSibling : row.previousElementSibling;
    if (!next) return dy > 0; // Up from the first row may intentionally reach the toolbar.
    target = next.querySelector('.watch-channel');
    if (current.matches('.timeline-show,button.timeline-empty')) {
      const at = current.offsetLeft + current.offsetWidth / 2;
      const cells = [...next.querySelectorAll('.timeline-show')];
      const match = cells.find((cell) => cell.offsetLeft <= at && cell.offsetLeft + cell.offsetWidth > at);
      if (!match && !timelineProgrammes.has(target?.dataset.watchChannel)) {focusTimelineWhenReady(next,at);return true;}
      target=match || next.querySelector('button.timeline-empty') || target;
    }
  } else if (current.classList.contains('watch-channel')) {
    if (dx > 0) {
      if (timelineProgrammes.has(current.dataset.watchChannel) && !row.querySelector('.timeline-show') && !byId('timeline-next').disabled) resetTimeline(timelineStart + timelineDuration);
      focusTimelineWhenReady(row);
    } else if (dx < 0 && !byId('timeline-previous').disabled) {
      resetTimeline(timelineStart - timelineDuration);
      focusTimelineWhenReady(row,Infinity);
    }
    return true;
  } else {
    target = dx > 0 ? current.nextElementSibling : current.previousElementSibling;
    if (!target && dx > 0 && !byId('timeline-next').disabled) {
      resetTimeline(timelineStart + timelineDuration);
      focusTimelineWhenReady(row);
      return true;
    }
    if (!target && dx < 0) {
      if (!byId('timeline-previous').disabled) {
        resetTimeline(timelineStart - timelineDuration);
        focusTimelineWhenReady(row,Infinity);
        return true;
      }
      target=row.querySelector('.watch-channel');
    }
  }
  if (target) { if(target.matches('.timeline-show,button.timeline-empty'))focusTimelineCell(target);else target.focus(); scheduleTimelineLoad(); }
  return true;
}

timelineViewport.addEventListener('scroll', scheduleTimelineLoad, {passive: true});
window.addEventListener('resize', scheduleTimelineLoad);
byId('timeline-previous').onclick = () => resetTimeline(timelineStart - 4 * halfHour);
byId('timeline-next').onclick = () => resetTimeline(timelineStart + 4 * halfHour);
byId('timeline-now').onclick = () => resetTimeline();
setInterval(() => {
  if (activeView !== 'watch' || playerMenu !== 'guide') return;
  updateTimelineClock();
  if (Date.now() - timelineUpdated > 5 * 60_000) {
    timelineUpdated = Date.now();
    // Keep the focused programme until the user next changes the time window.
    for (const id of timelineProgrammes.keys()) {
      if (!timelineRows.get(id)?.contains(document.activeElement)) timelineProgrammes.delete(id);
    }
    scheduleTimelineLoad();
  }
}, 30_000);

byId('timeline-day').onchange=()=>{const v=byId('timeline-day').value;if(v){const date=new Date(v+'T00:00:00');if(Number.isFinite(date.getTime()))resetTimeline(date.getTime());}};
