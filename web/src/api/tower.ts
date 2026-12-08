// A tower behind a reverse proxy cannot discover its public address, so a deployment
// states it (`--external-url`) and the tower reports it on /v1/info. The fallback is the
// browser's current origin, which is wrong when a tower has several names.

/** towerURL is the address to put in a `--tower` flag. */
export function towerURL(externalURL?: string): string {
  const configured = externalURL?.trim();
  if (configured) return configured.replace(/\/+$/, "");
  return window.location.origin;
}

/**
 * towerHost names which tower this is for the console header. It prefers the configured
 * name over the tab's address, so staging and production tabs can be told apart.
 */
export function towerHost(externalURL?: string): string {
  try {
    return new URL(towerURL(externalURL)).host;
  } catch {
    return window.location.host;
  }
}
