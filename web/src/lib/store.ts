// localStorage, or nothing where the browser refuses it: some do in a frame on
// another site's page.
export function load(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}

export function store(key: string, value: string) {
  try {
    localStorage.setItem(key, value);
  } catch {
    // Forgotten on the next load.
  }
}
