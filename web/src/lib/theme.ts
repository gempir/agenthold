export type Theme = 'dark' | 'light';

const KEY = 'agenthold.theme';

function syncThemeColor(theme: Theme) {
  const meta = document.querySelector?.('meta[name="theme-color"]');
  if (meta)
    meta.setAttribute('content', theme === 'light' ? '#fafafa' : '#0a0a0a');
}

/** Restore the saved theme before rendering the app, without an inline script. */
export function restoreTheme() {
  try {
    if (localStorage.getItem(KEY) === 'light') {
      document.documentElement.dataset.theme = 'light';
      syncThemeColor('light');
    } else {
      syncThemeColor('dark');
    }
  } catch {
    // Storage may be unavailable; keep the default dark theme.
  }
}

export function getTheme(): Theme {
  return document.documentElement.dataset.theme === 'light' ? 'light' : 'dark';
}

/** Applies the theme to <html> and remembers it; dark is the default. */
export function setTheme(t: Theme) {
  if (t === 'light') document.documentElement.dataset.theme = 'light';
  else delete document.documentElement.dataset.theme;
  syncThemeColor(t);
  try {
    if (t === 'light') localStorage.setItem(KEY, t);
    else localStorage.removeItem(KEY);
  } catch {
    // storage unavailable: the choice lasts for this page only
  }
}
