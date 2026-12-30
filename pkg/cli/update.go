package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/PacketStream-LLC/mole/pkg/release"
)

// updateCheck is what `mole update check --json` prints.
type updateCheck struct {
	Current string `json:"current"`
	// Latest is the newest release, without its "v".
	Latest string `json:"latest"`
	// Available says the newest release is newer than this build and, when an asset
	// was asked for, already carries it.
	Available bool `json:"available"`
	// URL is the asset in that release, or the release's page.
	URL string `json:"url"`
}

func newUpdateCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "update", Short: "Look for a newer mole"}
	var asJSON bool
	var asset string
	check := &cobra.Command{
		Use:   "check",
		Short: "Say whether a newer mole has been released",
		Long: "Says whether a newer mole has been released. It asks only where the latest release\n" +
			"is, and changes nothing: run the install script again to update.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), 15*time.Second)
			defer cancel()
			res, err := checkUpdate(ctx, version(), asset)
			if err != nil {
				return fmt.Errorf("look for the latest release: %w", err)
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return json.NewEncoder(out).Encode(res)
			}
			if res.Available {
				fmt.Fprintf(out, "mole %s is available (this is %s): %s\n", res.Latest, res.Current, res.URL)
			} else {
				fmt.Fprintf(out, "mole %s is the latest release; this is %s.\n", res.Latest, res.Current)
			}
			return nil
		},
	}
	check.Flags().BoolVar(&asJSON, "json", false, "print the answer as JSON")
	check.Flags().StringVar(&asset, "asset", "", "a file the release must carry to count, as an app that updates from it asks (Mole.dmg)")
	cmd.AddCommand(check)
	return cmd
}

// checkUpdate finds the latest release where release.URL says releases are.
func checkUpdate(ctx context.Context, current, asset string) (updateCheck, error) {
	res := updateCheck{Current: strings.TrimPrefix(current, "v")}
	base, static := release.URL()
	if static {
		return checkStatic(ctx, base, res, asset)
	}
	return checkGitHub(ctx, base, res, asset)
}

// checkStatic reads the latest tag from <base>/latest/VERSION, and looks for the asset in
// <base>/<tag>/.
func checkStatic(ctx context.Context, base string, res updateCheck, asset string) (updateCheck, error) {
	resp, err := httpDo(ctx, http.MethodGet, base+"/latest/VERSION")
	if err != nil {
		return res, err
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64))
	resp.Body.Close()
	if err != nil {
		return res, err
	}
	tag := strings.TrimSpace(string(body))
	if _, ok := parseVersion(tag); resp.StatusCode != http.StatusOK || !ok {
		return res, fmt.Errorf("no release found at %s (%d)", base, resp.StatusCode)
	}
	res.Latest, res.URL = strings.TrimPrefix(tag, "v"), base+"/"+url.PathEscape(tag)+"/"+url.PathEscape(asset)
	if !newer(res.Latest, res.Current) {
		return res, nil
	}
	if asset != "" {
		resp, err := httpDo(ctx, http.MethodHead, res.URL)
		if err != nil {
			return res, err
		}
		resp.Body.Close()
		// The tag is written last, but a release can still be missing one file, as one
		// without its app yet.
		if resp.StatusCode == http.StatusNotFound {
			return res, nil
		}
		if resp.StatusCode >= 400 {
			return res, fmt.Errorf("%s answered %d", res.URL, resp.StatusCode)
		}
	}
	res.Available = true
	return res, nil
}

func httpDo(ctx context.Context, method, at string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, at, nil)
	if err != nil {
		return nil, err
	}
	return http.DefaultClient.Do(req)
}

// checkGitHub finds the latest release by where GitHub redirects "latest" to, which
// takes no API call and so has no rate limit to run into.
func checkGitHub(ctx context.Context, base string, res updateCheck, asset string) (updateCheck, error) {
	at := base + "/latest"
	if asset != "" {
		at += "/download/" + url.PathEscape(asset)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, at, nil)
	if err != nil {
		return res, err
	}
	// Redirects are followed, as a repository that moved answers with one, up to the
	// address that names the release: where that one leads is the file's storage.
	client := &http.Client{CheckRedirect: func(_ *http.Request, via []*http.Request) error {
		if _, ok := releaseTag(via[len(via)-1].URL, asset); ok {
			return http.ErrUseLastResponse
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}}
	resp, err := client.Do(req)
	if err != nil {
		return res, err
	}
	resp.Body.Close()
	tag, ok := releaseTag(resp.Request.URL, asset)
	if !ok {
		return res, fmt.Errorf("no release found at %s", at)
	}
	res.Latest, res.URL = strings.TrimPrefix(tag, "v"), resp.Request.URL.String()
	if !newer(res.Latest, res.Current) {
		return res, nil
	}
	// GitHub names the file in the latest release whether or not it is there: a release
	// gets its app some time after its tag. Only "not found" means that.
	if asset != "" && resp.StatusCode == http.StatusNotFound {
		return res, nil
	}
	if resp.StatusCode >= 400 {
		return res, fmt.Errorf("%s answered %d", res.URL, resp.StatusCode)
	}
	res.Available = true
	return res, nil
}

// releaseTag reads the tag out of .../releases/tag/v1.2.3, or out of
// .../releases/download/v1.2.3/<asset> when an asset was asked for.
func releaseTag(u *url.URL, asset string) (string, bool) {
	dir, tag := path.Split(u.Path)
	if asset != "" {
		dir, tag = path.Split(path.Dir(u.Path))
		dir = strings.TrimSuffix(dir, "download/") + "tag/"
	}
	if _, ok := parseVersion(tag); !ok || !strings.HasSuffix(dir, "/releases/tag/") {
		return "", false
	}
	return tag, true
}

// newer says release a is newer than build b. A build whose version cannot be read
// ("dev") is never told to update.
func newer(a, b string) bool {
	x, ok := parseVersion(a)
	y, ok2 := parseVersion(b)
	if !ok || !ok2 {
		return false
	}
	for i := 0; i < 3; i++ {
		if x.n[i] != y.n[i] {
			return x.n[i] > y.n[i]
		}
	}
	// 1.2.3 follows 1.2.3-rc.1.
	// shortcut: two pre-releases of one version are not ordered, order them if releases/latest ever names one.
	return !x.pre && y.pre
}

type parsedVersion struct {
	n   [3]int
	pre bool
}

// parseVersion reads 1.2.3, v1.2.3 and 1.2.3-rc.1.
func parseVersion(s string) (parsedVersion, bool) {
	var v parsedVersion
	s = strings.TrimPrefix(s, "v")
	s, _, _ = strings.Cut(s, "+")
	s, _, v.pre = strings.Cut(s, "-")
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return v, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return v, false
		}
		v.n[i] = n
	}
	return v, true
}
