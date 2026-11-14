/** Preferences are optional: blocked or full browser storage mustn't break a page. */
export const preferences = {
  getItem(key: string): string | null {
    try {
      return localStorage.getItem(key);
    } catch {
      return null;
    }
  },
  setItem(key: string, value: string): void {
    try {
      localStorage.setItem(key, value);
    } catch {
      /* Keep the in-memory choice. */
    }
  },
};
