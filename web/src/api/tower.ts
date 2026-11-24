// Where this tower is, as agents should be told.
//
// A tower cannot discover this about itself: its listen address is a BIND, and behind
// a reverse proxy the scheme, host and port a client uses all belong to the proxy and
// appear nowhere locally. So a deployment states it (`--external-url`), the tower
// reports it on /v1/info, and this is where the UI reads it.
//
// The fallback is the origin the browser is already talking to, which is right for the
// common case of a tower with one name, and wrong exactly when a deployment has
// several. That is why the configured value wins whenever it exists.

/** towerURL is the address to put in a `--tower` flag. */
export function towerURL(externalURL?: string): string {
  const configured = externalURL?.trim();
  if (configured) return configured.replace(/\/+$/, "");
  return window.location.origin;
}

/**
 * towerHost names which tower this is, for the console's own header.
 *
 * An operator with a staging and a production tower open in two tabs needs to know
 * which one they are about to delete from, so this prefers the deployment's own name
 * over whichever address that tab happens to have loaded.
 */
export function towerHost(externalURL?: string): string {
  try {
    return new URL(towerURL(externalURL)).host;
  } catch {
    return window.location.host;
  }
}
