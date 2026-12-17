# Web UI design

Why the admin console (`web/`) is built the way it is. **It may be out of date: the code is
the truth.** Read the source before acting on this.

The console is opened when something is not working. It should say what is broken and
which hop to look at.

- **Reachability is derived once**, in `web/src/api/health.ts`, and every page reads the
  result: a state plus a sentence naming the blocking hop. A tunnel needs its client
  connected, and a `relayed` one also needs a connected server that advertises an endpoint.
  - A client the caller cannot see makes the tunnel `unknown`, not `unreachable`.
  - Nothing is blamed until clients and servers have loaded.
  - A server that is connected but advertises no endpoint has its own state.
- **Status is a word and a shape**, never colour alone. The four glyphs in
  `web/src/components/icons.tsx` are hand-drawn to differ in outline at 14px.
- **shadcn/ui on Tailwind v4**, vendored in `web/src/components/ui`.
  - The sidebar's open state is read back from its cookie (`web/src/lib/sidebar-state.ts`);
    upstream leaves that to a server layout.
  - Dark mode follows the OS (`web/src/lib/color-scheme.ts`). There is no toggle.
  - Status colours (`--up`, `--down`, `--warn`, `--idle`) are tokens in `web/src/index.css`.
- **The sidebar collapses to icons**, and a count becomes a dot. Counts show only when
  non-zero.
- **Overview** leads with a verdict, then the numbers, then what needs attention, each
  linking to the blocking hop.
- **Client page** (`/clients/:id`) is the tunnels list filtered to one client; there is no
  single-client endpoint, since the lists are needed anyway. The Blocking column shows only
  when a row's cause is not this client. An ephemeral client explains that it cannot export
  instead of showing an empty table. A client missing from the list may be deleted, expired
  or someone else's, and the page says so.
- **Traffic** (`web/src/components/Traffic.tsx`) is one card on the overview, a client and
  a tunnel: the last 24 hours by the hour. It asks once, grouped by `type` and `rating`, and switches
  between combined, relayed and peer-to-peer in the browser, so the relayed (billed)
  figure is never a sum that includes what clients report. Billed bars are solid,
  zero-rated ones outlined and peer-to-peer hatched; zero-rated is named only when there is
  some. The sentence under the chart says which figures are billed and
  which are a client's claim. A tower that names no `type` gets no switch. There is no
  chart library: the bars are flex boxes.
- **Zero-rating** (`/zero-rating`, admins) lists every exemption; a client and a server also
  have a button, since that is where one is looked at. Exempting a server that allows
  ingress warns: clients choose their server.
- **Writes are dialogs.** A two-choice field is a toggle group. A choice already made by
  where the dialog was opened from is stated, not asked. Editing opens at once with
  skeletons.
- **Narrow screens:** no sideways scrolling at 390px. Context columns (owner, times, ids)
  drop; columns that carry an answer fold into the primary cell. Row actions collapse into
  a menu, except the destructive one.
- **Loading** is skeleton rows in the real layout. "No rows", "no matches" and an error
  are three different states.
- **Serving:** embedded in the tower with the `embedui` build tag. `index.html` is
  `no-cache`, hashed assets cache for a day, and a miss under `/assets/` is a 404.
