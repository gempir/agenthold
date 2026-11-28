export type Theme = 'dark' | 'light';

const KEY = 'agenthold.theme';

/** Restore the saved theme before rendering the app, without an inline script. */
export function restoreTheme() {
  try {
    if (localStorage.getItem(KEY) === 'light')
      document.documentElement.dataset.theme = 'light';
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
  try {
    if (t === 'light') localStorage.setItem(KEY, t);
    else localStorage.removeItem(KEY);
  } catch {
    // storage unavailable: the choice lasts for this page only
  }
}
