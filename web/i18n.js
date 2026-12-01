'use strict';
// Localization belongs to the browser; it never mutates playlist/EPG data or server logs.
const uiLanguage = (() => {
  try { const saved = localStorage.getItem('ladimtv-language'); if (['cs','en','sk'].includes(saved)) return saved; } catch {}
  return 'cs';
})();
const uiLocale = {cs:'cs-CZ', en:'en-GB', sk:'sk-SK'}[uiLanguage];
const i18nIndex = uiLanguage === 'en' ? 0 : 1;
function hasTranslation(key) { return Object.prototype.hasOwnProperty.call(i18nCatalog,key); }
function tr(key, ...args) {
  const translated = uiLanguage === 'cs' ? key : (hasTranslation(key) ? i18nCatalog[key][i18nIndex] : key);
  return translated.replace(/\{(\d+)\}/g, (match,n) => n < args.length ? String(args[n]) : match);
}
// Diagnostics are translated only at known message boundaries. Unrecognized provider/OS
// details are retained verbatim; user-provided channel names and programme data are untouched.
const uiTemplateKeys = new Set(["Časové okno: {0} · {1}–{2}"," · Poslední úspěšné načtení {0}", " · až {0}p", " · mimo filtr {0}", "Aktuálně {0} · {1}", "Další pokus nejdříve {0}", "Hromadná úprava · {0} kanálů", "Kanál s číslem {0} není v playlistu.", "Načteno {0}", "Nedostupný ({0})", "Nejzazší konec pořadu {0}", "Obnovuji připojení · pokus {0} ze 3…", "Odpovídající streamy: {0}", "Přehrát {0}", "Přepsáno adres streamů: {0}.", "Přesunout {0}", "Přečíslováno kanálů: {0}.", "Původní název · {0}", "Stiskněte nové tlačítko pro „{0}“.", "Tlačítko {0}", "Uložit pro {0} kanálů", "Upraveno kanálů: {0}.", "Upravit {0}", "Vybrat {0}", "Vybráno {0}{1}", "Zobrazeno {0} z {1}", "{0} kanálů: {1}.", "{0} pořadů", "{0} s pořady", "{0} stanic v katalogu", "{0} v playlistu · {1} s EPG · {2} skrytých", "{0} · {1} · Změnit tlačítko", "Číslo kanálu {0}"]);
const diagnosticPatterns = Object.keys(i18nCatalog).filter(k=>/\{\d+\}/.test(k) && !uiTemplateKeys.has(k)).map(key=>{
  const escape = s=>s.replace(/[.*+?^${}()|[\]\\]/g,'\\$&');
  const pieces=key.split(/\{\d+\}/); return {key, regex:new RegExp('^'+pieces.map(escape).join('(.+?)')+'$')};
}).sort((a,b)=>b.key.length-a.key.length);
function trDiagnostic(message, depth=0) {
  if (typeof message!=='string' || uiLanguage==='cs' || depth>5) return message;
  if (hasTranslation(message)) return tr(message);
  for (const {key,regex} of diagnosticPatterns) {
    const m=message.match(regex);
    if(m) return tr(key,...m.slice(1).map(v=>trDiagnostic(v,depth+1)));
  }
  if(message.startsWith('/broadcast: '))return '/broadcast: '+trDiagnostic(message.slice(12),depth+1);
  return message;
}
function localizeDocument() {
  document.documentElement.lang=uiLanguage;
  // Called before the other app scripts initialize, so only static UI text is traversed.
  const walker=document.createTreeWalker(document.body,NodeFilter.SHOW_TEXT);
  while(walker.nextNode()) {
    const node=walker.currentNode, raw=node.nodeValue, key=raw.trim();
    if(key && hasTranslation(key))node.nodeValue=raw.replace(key,tr(key));
  }
  for(const node of document.querySelectorAll('[title],[aria-label],[placeholder],[alt]')){
    for(const attr of ['title','aria-label','placeholder','alt']){
      const val=node.getAttribute(attr);if(val && hasTranslation(val))node.setAttribute(attr,tr(val));
    }
  }
  const selects=Array.from(document.querySelectorAll('[data-language]'));
  for(const select of selects){
    select.value=uiLanguage;
    select.addEventListener('change',()=>{
      const value=select.value;
      if(value===uiLanguage||!['cs','en','sk'].includes(value))return;
      if(!window.confirm(tr('Změna jazyka znovu načte stránku. Neuložené změny mohou být ztraceny. Pokračovat?'))){select.value=uiLanguage;return;}
      try {localStorage.setItem('ladimtv-language',value);} catch {select.value=uiLanguage;return;}
      location.reload();
    });
  }
}
localizeDocument();
