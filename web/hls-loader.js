'use strict';
// All builds are local to the package. Prefer full HLS.js; retain the older light build as last resort.
const hlsReady = (async () => {
  for(const file of ['hls.min.js','hls.light.min.js']) {
    const loaded=await new Promise(resolve=>{
      const script=document.createElement('script');
      script.src='/vendor/'+file;
      script.onload=()=>resolve(typeof window.Hls==='function' && typeof window.Hls.isSupported==='function');
      script.onerror=()=>resolve(false);
      document.head.append(script);
    });
    if(loaded){console.info('LadimTV HLS:',file,window.Hls.version);return file;}
  }
  console.warn('LadimTV: no local HLS.js build available; native playback may still work.');
  return null;
})();
