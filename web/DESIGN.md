# Admin console design

The console is an operations tool. An operator opens it because something is not
working, and it has one job: say what is broken and which hop to go look at.
Everything below follows from that.

## The problem the old UI had

The tower's API returns `tunnels`, `clients` and `servers` as three flat lists.
`TunnelInfo` carries an id, a name, a mode and a `client_id` — and no health
field, because reachability is not a property of a tunnel. It is a property of
the *path*: the exporting client must hold a live control connection, and a
`relayed` tunnel additionally needs a mesh server that is connected and
advertising an endpoint a consumer can dial.

The old UI rendered those three lists as three tables of identifiers. That put
the join on the operator: read a `client_id` off a tunnel row, find that UUID in
the clients table, then remember whether the mode also implies a server
requirement. A console that prints identifiers and leaves the reasoning to a
human is not answering the question it was opened for.

## The central decision

The join happens once, in `src/api/health.ts`, and every page reads the result.
`resolveTunnel` returns a reachability value plus a *reason sentence* naming the
blocking hop. This is the whole design: the UI states conclusions, not inputs.

Three consequences worth naming:

- **`unknown` is not `unreachable`.** A non-admin caller may see a tunnel whose
  client belongs to another owner and is therefore absent from the clients list.
  Calling that path broken would be a guess. It says the state cannot be read.
- **A pending fetch is not a verdict.** Tunnels can arrive before clients and
  servers do, and an empty map that has not loaded looks identical to one that
  omits a client for permission reasons. `resolveAll` takes a `resolved` flag so
  a first paint cannot blame the wrong hop. It withholds the reason instead.
- **"Connected" and "usable" differ for servers.** A server that is connected but
  advertising no endpoint cannot carry a relayed tunnel. That state is confusing
  enough to deserve its own sentence rather than being folded into "connected".

## Status must not rely on colour

Every status renders as a **word plus a glyph with a distinct shape** — filled
disc, triangle, hollow ring, dash (`src/components/icons.tsx`). Colour agrees
with the shape but never carries the meaning alone. Roughly one in twelve men has
some form of colour vision deficiency, and an operator reading a red/green table
at 3am on a dim laptop is the case this has to survive.

This is the one place the console keeps hand-drawn SVG instead of taking what the
component library offers. Lucide's status icons are drawn on a common grid at a
common stroke weight, which is what makes an icon set look coherent — and also
what makes two of them indistinguishable once they are 14px in a table cell and
the only thing differing is hue. These four are drawn to differ in silhouette
first.

## Foundation

Tailwind v4 and shadcn/ui, installed via `npx shadcn@latest add dashboard-01`.
The components are vendored under `src/components/ui/`, which is the point of
choosing shadcn: they are source, so `DataTable` and `Status` can keep the
behaviour above instead of arguing with a dependency.

The block ships Next.js-flavoured, so the adaptation is worth recording:

- `dashboard-01`'s demo payload (chart, drag-and-drop table, tab strip) was
  removed along with the deps that only it used. What was kept is the shell —
  sidebar, header, cards — and the primitives.
- **`SidebarProvider` writes a `sidebar_state` cookie but never reads it.**
  Upstream a server layout reads it back as `defaultOpen`. This console is a
  static SPA, so the write was one-way and a collapsed rail sprang back open on
  every reload. `src/lib/sidebar-state.ts` closes the loop.
- **Dark mode keys off a `.dark` class, not a media query.** There is no theme
  toggle on purpose — a preference we own is one we then persist, sync across
  tabs and explain. `src/lib/color-scheme.ts` bridges the OS setting to the
  class and stops there.
- `--up`/`--down`/`--warn`/`--idle` are declared alongside shadcn's tokens in
  `src/index.css` so status colour is themed by the same mechanism as everything
  else. `tabular-nums` is set globally: counts sit in a column and digits that
  shift width make a changing number look like a moving one.

## Layout

A persistent left sidebar with an Overview landing page. Nav counts show only
when non-zero, so a quiet nav means a healthy mesh and any number in it means
something needs attention.

The sidebar **collapses to icons rather than sliding away**, because a count that
disappears with the label takes the reason to look with it. At icon width the
number cannot fit, so it degrades to a dot instead of vanishing: less precise,
still the signal that something is wrong.

Overview leads with a verdict sentence, then the arithmetic, then a "Needs
attention" list where each entry names the blocking hop and links to it. Lead
with the conclusion; an operator mid-incident reads the first line and acts.

## Client detail: the count was the question, not the answer

The clients table can say a machine is offline and that this costs three tunnels.
That number is where the old flow stalled: learning *which* three meant copying a
UUID to the tunnels page and filtering by it. `/clients/:id` is that filter,
already applied.

- **The lead sentence is the impact, not the state.** "Offline" is on the status
  glyph already. The sentence beneath says what it costs — every tunnel it
  exports unreachable until it reconnects — because the impact is what gets acted
  on.
- **A per-row cause that repeats the headline is noise.** On this page the
  Blocking column would read "Its client is offline" on every row, which buries
  the one row whose problem is a *server*. So the column appears only when some
  row's cause points away from this machine, and the derived reason is otherwise
  left to the identity card to state once.
- **Ephemeral clients get a different page, not an empty one.** An ephemeral client
  is consume-only on a renewable lease, so it exports nothing *by construction*. An
  empty tunnel table would read as "none yet" and invite an operator to add one,
  so the section explains the constraint and the add affordance is absent. The
  lease renders as a countdown, because a deadline run through `relativeTime`
  reads as a negative age.
- **A missing client is not an error.** Deleted, lease reaped, or owned by
  someone else all arrive as an id absent from the list, and the console cannot
  tell them apart. It names all three rather than picking one.

There is no `GET /v1/clients/{id}` on the tower, so this selects from the list.
That is not a stopgap: the tunnels and servers lists are needed anyway to derive
reachability for the rows, so a single-client endpoint would save no round trip.

Every place a client id appears now links here — the clients table, the tunnels
table's client column, and Overview's blocking hop, which previously landed on
the *list* and made the operator find the machine the join had already
identified.

## Writes are dialogs, not panels

Defining a tunnel is a task with an outcome, so it belongs in a `Dialog`. It used
to open as a `Card` above the listing, which meant clicking "Add tunnel" pushed
the rows an operator was reading down the page, and at 390px the form landed
off-screen with no sign anything had happened.

Three consequences fall out of that shape:

- **The trigger stays put.** The old version hid the "Add tunnel" button while
  the form was open, so the control that opened it vanished and the page had two
  states to reason about. A dialog owns its own dismissal, so the button stays.
- **Two-choice fields stop being dropdowns.** Mode is `relayed` or `direct`, so
  it is a `ToggleGroup`: both options stay visible, and the description under it
  explains the *selected* one rather than making the operator open a menu to see
  what the alternative was.
- **A settled choice is stated, not asked.** Opening the dialog from a client
  already answers which machine serves the tunnel, so that dialog drops the
  client field entirely and names the machine in its description instead. The
  previous version rendered a disabled dropdown with one entry — a control that
  looks interactive, isn't, and takes up a field's worth of attention.

Editing loads the target in its own request. The dialog opens on the click and
shows skeletons in the field layout, rather than the old behaviour of appearing
only once the response landed, which read as a dead button.

## Narrow viewports: fold, do not hide

A table that scrolls sideways hides content behind a gesture nobody discovers,
and the narrow view is the one read from a phone mid-incident. So:

- Columns carrying **context** (owner, timestamps, ids) are `optional` and drop.
- Columns carrying **an answer** fold into the primary cell instead of dropping.
  The primary cell restates them behind `md:hidden`, so they appear only at the
  widths where their real column is gone and nothing renders twice.
- **Row actions collapse into a menu.** The destructive action stays a visible
  button — it is the one an operator is looking for, and burying a delete makes
  it feel safer than it is — while the rest move behind `RowActions`. Four
  buttons per row is what made the users table overflow.

Target: zero horizontal overflow at 390px on every page, verified at 390 and
1440 across every route.

## Loading and empty states

Loading renders skeleton rows in the real column layout, not a spinner, so the
page does not reflow when data arrives.

"No rows" and "no matches" are separate states. Collapsing them makes a filter
with no hits look identical to a fresh install, and makes a failed request look
like an empty deployment. `DataTable` takes `empty` and `noMatches` separately
and an `error` that renders as an alert rather than as emptiness.

## Serving

The UI is embedded into the tower binary with `go:embed` behind the `embedui`
build tag, so the default build stays API-only. Vite content-hashes asset
filenames, so assets cache hard for a day; `index.html` is served with
`no-cache` because it *names* those hashed files and a stale copy points at
bundles that no longer exist after an upgrade — a blank console until it expires.
A miss under `/assets/` returns 404 rather than the SPA shell, so a broken deploy
fails visibly instead of parsing HTML as JavaScript.
