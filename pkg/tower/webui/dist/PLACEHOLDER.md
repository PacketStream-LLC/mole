This file exists so `go build -tags embedui` can compile before the admin UI has
been built.

//go:embed requires its target directory to exist and contain at least one
embeddable file at compile time, but web/dist is a build artifact that is not
committed. Without a tracked file here, the embedui build would fail with
"pattern all:dist: no matching files found" in a fresh clone.

scripts/build-ui copies the real output of `npm run build` (in web/) alongside this
file. The tower decides whether to serve the UI by looking for index.html in the
embedded assets, so a binary that embeds only this placeholder stays API-only
rather than serving a broken page.
