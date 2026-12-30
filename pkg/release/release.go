// Package release says where mole's releases are published: `mole update check` looks
// there, and the install scripts a tower serves download from there.
package release

import "strings"

var (
	url    = "https://github.com/PacketStream-LLC/mole/releases"
	static bool
)

// Set points mole at releases published elsewhere; a distribution calls it from init().
// Unless static, u is a GitHub releases page (https://github.com/<owner>/<repo>/releases).
// A static u is a plain tree of files, as a bucket serves it: each release's files in
// <u>/<tag>/, the latest one's files copied to <u>/latest/, and its tag in
// <u>/latest/VERSION.
func Set(u string, isStatic bool) {
	url, static = strings.TrimSuffix(u, "/"), isStatic
}

// URL is where the releases are, and whether it is a static tree.
func URL() (string, bool) { return url, static }

// LatestDownload is where the latest release's files are, by name.
func LatestDownload() string {
	if static {
		return url + "/latest"
	}
	return url + "/latest/download"
}
