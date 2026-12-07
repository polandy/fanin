// The theme choice: the system scheme (no data-theme), dark or light; it is remembered in localStorage.
export const THEME_KEY = 'fanin.theme';
export const THEMES = [null, 'dark', 'light'];
const THEME_WORD = { null: 'system', dark: 'dark', light: 'light' };

// storedTheme is the remembered choice, null for the system scheme or an unreadable store.
export function storedTheme() {
  try {
    const t = localStorage.getItem(THEME_KEY);
    return THEMES.includes(t) ? t : null;
  } catch (e) { return null; }
}

// nextTheme is the choice after t: system, dark, light, system.
export const nextTheme = (t) => THEMES[(THEMES.indexOf(t) + 1) % THEMES.length];

// applyTheme sets the root's data-theme and remembers t; null removes both.
export function applyTheme(t) {
  if (t) document.documentElement.dataset.theme = t; else delete document.documentElement.dataset.theme;
  try {
    if (t) localStorage.setItem(THEME_KEY, t); else localStorage.removeItem(THEME_KEY);
  } catch (e) { /* storage blocked: the choice lasts until the reload */ }
}

// themeInit wires the toggle in the header and the ⋯ menu that holds it on a phone.
export function themeInit() {
  const btn = document.getElementById('theme');
  const more = document.getElementById('more');
  const menu = document.getElementById('more-menu');
  let current = storedTheme();
  const paint = () => {
    btn.textContent = 'Theme: ' + THEME_WORD[current];
    btn.setAttribute('aria-label', 'Theme: ' + THEME_WORD[current] + '. Change');
  };
  const setMenu = (open) => {
    menu.classList.toggle('open', open);
    more.setAttribute('aria-expanded', String(open));
  };
  applyTheme(current);
  paint();
  btn.addEventListener('click', () => { current = nextTheme(current); applyTheme(current); paint(); });
  more.addEventListener('click', () => setMenu(!menu.classList.contains('open')));
  document.addEventListener('keydown', (ev) => {
    if (ev.key === 'Escape' && menu.classList.contains('open')) { setMenu(false); more.focus(); }
  });
  document.addEventListener('click', (ev) => {
    if (!ev.target.closest('.more') || ev.target.closest('.menu-link')) setMenu(false);
  });
}
