'use strict';

// Allow the server to try both the primary and backup FFmpeg inputs.
const ffmpegPlaybackTimeout = 33_000;
function startupTimeout(channel,format){
  const count=channel.backupCount ?? (channel.edit?.backups ? channel.edit.backups.split(',').length : channel.edit?.backup ? 1:0);
  return (format==='compat'?ffmpegPlaybackTimeout:14_000)+count*(format==='compat'?30_000:22_000);
}

function mediaKey() {
  return Array.from(crypto.getRandomValues(new Uint8Array(12)), (byte) => byte.toString(16).padStart(2, '0')).join('');
}

function supportsMPEGTS() {
  return Boolean(window.mpegts?.getFeatureList().mseLivePlayback);
}

function mediaFormats(video, kind, transcoding, preferTranscoding) {
  const ts = supportsMPEGTS();
  const nativeHLS = Boolean(video.canPlayType('application/vnd.apple.mpegurl'));
  const hls = window.Hls?.isSupported();
  const formats = kind === 'native' ? ['native', ts && 'mpegts', hls && 'hls']
    : kind === 'hls' ? [hls && 'hls', nativeHLS && 'native']
    : [ts && kind, kind === 'mpegts' && video.canPlayType('video/mp2t') && 'native'];
  if (transcoding && ts) {
    if (preferTranscoding) formats.unshift('compat');
    else formats.push('compat');
  }
  return formats.filter(Boolean);
}

function attachMediaSource(video, source, format, attempt, play, failed, reloadManifest = false) {
  if (format === 'mpegts' || format === 'flv') {
    const engine = mpegts.createPlayer({type: format, isLive: true, url: source}, {
      enableStashBuffer: false, lazyLoad: false, autoCleanupSourceBuffer: true,
      liveBufferLatencyChasing: true, liveBufferLatencyMaxLatency: 5, liveBufferLatencyMinRemain: 1,
    });
    attempt.engine = engine;
    engine.on(mpegts.Events.ERROR, (type, detail, info) => {
      const reason = type === mpegts.ErrorTypes.NETWORK_ERROR ? 'network'
        : detail === mpegts.ErrorDetails.MEDIA_FORMAT_UNSUPPORTED || detail === mpegts.ErrorDetails.MEDIA_CODEC_UNSUPPORTED ? 'format' : 'decode';
      failed(info?.code, reason);
    });
    engine.attachMediaElement(video);
    engine.load();
    play();
  } else if (format === 'hls') {
    const engine = new Hls({liveSyncDurationCount: 2, maxBufferLength: 12});
    attempt.engine = engine;
    engine.on(Hls.Events.MANIFEST_PARSED, play);
    engine.on(Hls.Events.ERROR, (_event, data) => {
      if (!data.fatal) return;
      const status = data.response?.code;
      if (reloadManifest && Number(status) !== 429 && data.type === Hls.ErrorTypes.NETWORK_ERROR) {
        reloadManifest = false;
        engine.loadSource(source);
        engine.startLoad();
      } else {
        failed(status, data.type === Hls.ErrorTypes.NETWORK_ERROR ? 'network' : 'decode');
      }
    });
    engine.attachMedia(video);
    engine.loadSource(source);
  } else {
    video.src = source;
    play();
  }
}

function unloadMedia(video, attempt) {
  video.pause();
  try { attempt.engine?.destroy(); } catch { /* Removing the source also detaches the video. */ }
  video.removeAttribute('src');
  video.load();
}

function releaseMedia(key) {
  return fetch(`/api/playback/${key}/stop`, {method: 'POST', headers: {'X-LadimTV': '1'}, keepalive: true}).catch(() => {});
}

function mediaErrorReason(video) {
  return {2: 'network', 3: 'decode', 4: 'format'}[video.error?.code] || 'player';
}

function reportMediaError(key, channel, format, reason, status, preview = false) {
  const body = JSON.stringify({channel: channel.id, format, reason, status: Number(status) || 0, preview});
  // Some browsers report an aborted media fetch just before pagehide.
  setTimeout(() => {
    if (document.hidden) return;
    fetch(`/api/playback/${key}/error`, {
      method: 'POST', headers: {'X-LadimTV': '1', 'Content-Type': 'application/json'}, body,
    }).catch(() => {});
  }, 250);
}
