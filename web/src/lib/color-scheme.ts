/**
 * followSystemColorScheme keeps the `.dark` class in step with the OS. shadcn's tokens
 * key off a class, not a media query, and the console has no theme toggle of its own.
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
