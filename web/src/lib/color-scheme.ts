/**
 * followSystemColorScheme keeps the `.dark` class in step with the operator's OS.
 *
 * shadcn's tokens key off a class rather than a media query, but the console has no
 * theme toggle on purpose: a preference we own is a preference we then have to
 * persist, sync across tabs, and explain. The OS already knows, so this bridges the
 * media query to the class and stops there.
 */
export function followSystemColorScheme(): () => void {
  const query = window.matchMedia("(prefers-color-scheme: dark)");

  const apply = (dark: boolean) => {
    document.documentElement.classList.toggle("dark", dark);
    // Keeps form controls and scrollbars in step with the rest of the page.
    document.documentElement.style.colorScheme = dark ? "dark" : "light";
  };

  apply(query.matches);
  const onChange = (e: MediaQueryListEvent) => apply(e.matches);
  query.addEventListener("change", onChange);
  return () => query.removeEventListener("change", onChange);
}
