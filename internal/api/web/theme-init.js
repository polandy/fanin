// Sets the stored theme before the first paint; the toggle itself is theme.js.
try {
  const t = localStorage.getItem('fanin.theme');
  if (t === 'dark' || t === 'light') document.documentElement.dataset.theme = t;
} catch (e) { /* storage blocked: the system scheme applies */ }
