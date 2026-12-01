'use strict';

const previewDialog = byId('preview');
const previewVideo = byId('preview-video');
let previewPlayback;
let previewRelease = Promise.resolve();
let previewVersion = 0;
let previewChannel;

function closeOnBackdrop(dialog, close = () => dialog.close()) {
  let beganOutside = false;
  const outside = (event) => {
    if (event.target !== dialog) return false;
    const box = dialog.getBoundingClientRect();
    return event.clientX < box.left || event.clientX > box.right || event.clientY < box.top || event.clientY > box.bottom;
  };
  dialog.addEventListener('pointerdown', (event) => { beganOutside = outside(event); });
  dialog.addEventListener('click', (event) => {
    if (beganOutside && outside(event)) close();
    beganOutside = false;
  });
}

function stopPreview() {
  const attempt = previewPlayback;
  if (!attempt) return previewRelease;
  previewPlayback = undefined;
  clearTimeout(attempt.timeout);
  clearTimeout(attempt.videoTimeout);
  previewVideo.onplaying = null;
  previewVideo.onerror = null;
  previewVideo.onended = null;
  unloadMedia(previewVideo, attempt);
  previewRelease = releaseMedia(attempt.key);
  return previewRelease;
}

async function openPreview(channel) {
  previewChannel = channel;
  const version = ++previewVersion;
  const release = stopPreview();
  byId('preview-title').textContent = channel.name;
  const status = byId('preview-status');
  status.textContent = tr("Načítám náhled streamu…");
  if (!previewDialog.open) previewDialog.showModal();
  await release;
  if (version !== previewVersion || !previewDialog.open) return;
  const formats = mediaFormats(previewVideo, channel.kind, state.transcoding, channel.edit.quality ? channel.edit.quality !== "original" : state.settings.webTranscode);
  const start = (index) => {
    const format = formats[index];
    if (!format) {
      status.textContent = tr("Prohlížeč nepodporuje formát tohoto streamu.");
      reportMediaError(mediaKey(), channel, channel.kind, 'format', undefined, true);
      return;
    }
    const attempt = {key: mediaKey(), decoded: false};
    const playingStatus = formats[0] === 'compat' && format !== 'compat' ? tr("Náhled se přehrává bez FFmpeg.") : tr("Náhled se přehrává.");
    previewPlayback = attempt;
    byId('preview-play').textContent = tr("Pauza");
    const failed = async (code, reason = 'player') => {
      if (previewPlayback !== attempt) return;
      reportMediaError(attempt.key, channel, format, reason, code, true);
      const limit = Number(code) === 429;
      const tryNext = !limit && (format === 'compat' || !attempt.decoded) && index + 1 < formats.length;
      await stopPreview();
      if (version !== previewVersion || !previewDialog.open) return;
      if (tryNext) {
        if (format === 'compat') status.textContent = tr("Zkouším tento kanál bez FFmpeg…");
        start(index + 1);
      } else {
        byId('preview-play').textContent = tr("Přehrát");
        status.textContent = limit ? tr("Limit souběžných přehrávání je vyčerpaný.")
          : attempt.decoded ? tr("Stream se během náhledu zastavil.") : tr("Stream se nepodařilo přehrát.");
      }
    };
    const play = () => previewVideo.play().catch((error) => {
      if (previewPlayback !== attempt) return;
      if (error.name === 'NotAllowedError') {
        clearTimeout(attempt.timeout);
        attempt.blocked = true;
        byId('preview-play').textContent = tr("Přehrát");
        status.textContent = tr("Spusťte náhled tlačítkem Přehrát.");
      } else if (error.name !== 'AbortError') {
        failed();
      }
    });
    previewVideo.onplaying = () => {
      attempt.blocked = false;
      byId('preview-play').textContent = tr("Pauza");
      clearTimeout(attempt.timeout);
      if (channel.audioOnly || previewVideo.videoWidth) {
        attempt.decoded = true;
        status.textContent = playingStatus;
      } else {
        clearTimeout(attempt.videoTimeout);
        attempt.videoTimeout = setTimeout(() => {
          if (previewPlayback !== attempt) return;
          if (!previewVideo.videoWidth && index + 1 < formats.length) failed(undefined, 'video');
          else {
            attempt.decoded = true;
            status.textContent = previewVideo.videoWidth ? playingStatus : tr("Dostupný je pouze zvuk.");
            if (!previewVideo.videoWidth && !attempt.videoWarning) {
              attempt.videoWarning = true;
              reportMediaError(attempt.key, channel, format, 'video', undefined, true);
            }
          }
        }, 4000);
      }
    };
    previewVideo.onerror = () => failed(undefined, mediaErrorReason(previewVideo));
    previewVideo.onended = () => failed(undefined, 'ended');
    attempt.timeout = setTimeout(() => failed(undefined, 'startup'), startupTimeout(channel,format));
    try {
      const source = `/preview/${channel.id}?web=${attempt.key}`;
      attachMediaSource(previewVideo, format === 'compat' ? `${source}&compat=1` : source,
        format === 'compat' ? 'mpegts' : format, attempt, play, failed);
    } catch {
      failed();
    }
  };
  start(0);
}

closeOnBackdrop(byId('editor'), saveEditor);
closeOnBackdrop(previewDialog);
closeOnBackdrop(byId('rewrite-streams'));
byId('close-preview').onclick = () => previewDialog.close();
byId('preview-play').onclick = () => {
  if (previewPlayback?.blocked) {
    previewVideo.play().catch(() => { byId('preview-status').textContent = tr("Náhled se nepodařilo spustit."); });
  } else if (previewPlayback) {
    previewVersion++;
    stopPreview();
    byId('preview-play').textContent = tr("Přehrát");
    byId('preview-status').textContent = tr("Náhled je pozastavený.");
  } else if (previewChannel) {
    openPreview(previewChannel);
  }
};
byId('preview-mute').onclick = () => { previewVideo.muted = !previewVideo.muted; };
previewVideo.addEventListener('volumechange', () => {
  byId('preview-mute').textContent = previewVideo.muted ? tr("Zapnout zvuk") : tr("Ztišit");
});
previewDialog.addEventListener('close', () => {
  previewVersion++;
  stopPreview();
});
window.addEventListener('pagehide', () => {
  previewVersion++;
  if (previewDialog.open) previewDialog.close();
  stopPreview();
});
