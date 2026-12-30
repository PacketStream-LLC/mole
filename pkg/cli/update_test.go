package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PacketStream-LLC/mole/pkg/release"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"0.3.2", "0.3.1", true},
		{"0.3.1", "0.3.1", false},
		{"0.3.1", "v0.3.2", false},
		{"0.10.0", "0.9.9", true},
		{"1.0.0", "1.0.0-rc.1", true},
		{"1.0.0-rc.1", "1.0.0", false},
		{"0.3.2", "dev", false},
		{"0.3.2", "0.0.0", true},
	} {
		if got := newer(c.a, c.b); got != c.want {
			t.Errorf("newer(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

// GitHub as checkUpdate sees it: "latest" redirects to the newest tag, and names an
// asset in it whether or not the release carries one.
func TestCheckUpdate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		// The repository before it moved.
		case strings.HasPrefix(r.URL.Path, "/old/"):
			http.Redirect(w, r, strings.TrimPrefix(r.URL.Path, "/old"), http.StatusMovedPermanently)
		case r.URL.Path == "/releases/latest":
			http.Redirect(w, r, "/releases/tag/v0.3.2", http.StatusFound)
		case strings.HasPrefix(r.URL.Path, "/releases/latest/download/"):
			http.Redirect(w, r, "/releases/download/v0.3.2/"+strings.TrimPrefix(r.URL.Path, "/releases/latest/download/"), http.StatusFound)
		case r.URL.Path == "/releases/tag/v0.3.2":
		case r.URL.Path == "/releases/download/v0.3.2/Mole.dmg":
			http.Redirect(w, r, "/storage/Mole.dmg", http.StatusFound)
		case r.URL.Path == "/releases/download/v0.3.2/Busy.dmg":
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	oldURL, oldStatic := release.URL()
	defer release.Set(oldURL, oldStatic)
	release.Set(srv.URL+"/releases", false)

	for _, c := range []struct {
		current, asset string
		available      bool
		url            string
	}{
		{"0.3.1", "", true, "/releases/tag/v0.3.2"},
		{"v0.3.2", "", false, "/releases/tag/v0.3.2"},
		{"0.3.1", "Mole.dmg", true, "/releases/download/v0.3.2/Mole.dmg"},
		{"0.3.1", "NotThereYet.dmg", false, "/releases/download/v0.3.2/NotThereYet.dmg"},
	} {
		got, err := checkUpdate(context.Background(), c.current, c.asset)
		if err != nil {
			t.Fatalf("checkUpdate(%q, %q): %v", c.current, c.asset, err)
		}
		if got.Available != c.available || got.Latest != "0.3.2" || got.URL != srv.URL+c.url {
			t.Errorf("checkUpdate(%q, %q) = %+v, want available=%v url=%s", c.current, c.asset, got, c.available, c.url)
		}
	}

	// Only "not found" means the release has no such file yet.
	if _, err := checkUpdate(context.Background(), "0.3.1", "Busy.dmg"); err == nil {
		t.Error("checkUpdate with the asset unavailable: no error")
	}

	release.Set(srv.URL+"/old/releases", false)
	if got, err := checkUpdate(context.Background(), "0.3.1", "Mole.dmg"); err != nil || !got.Available || got.URL != srv.URL+"/releases/download/v0.3.2/Mole.dmg" {
		t.Errorf("checkUpdate from a moved repository = %+v, %v", got, err)
	}

	release.Set(srv.URL+"/nothing", false)
	if _, err := checkUpdate(context.Background(), "0.3.1", ""); err == nil {
		t.Error("checkUpdate with no release: no error")
	}
}

// A static tree, as a bucket serves it: the latest tag in latest/VERSION, the files by tag.
func TestCheckUpdateStatic(t *testing.T) {
	version := "v0.3.2\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest/VERSION":
			w.Write([]byte(version))
		case "/v0.3.2/Mole.dmg":
		case "/v0.3.2/Busy.dmg":
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	oldURL, oldStatic := release.URL()
	defer release.Set(oldURL, oldStatic)
	release.Set(srv.URL+"/", true)

	for _, c := range []struct {
		current, asset string
		available      bool
		url            string
	}{
		{"0.3.1", "", true, "/v0.3.2/"},
		{"v0.3.2", "", false, "/v0.3.2/"},
		{"0.3.1", "Mole.dmg", true, "/v0.3.2/Mole.dmg"},
		{"0.3.1", "NotThereYet.dmg", false, "/v0.3.2/NotThereYet.dmg"},
	} {
		got, err := checkUpdate(context.Background(), c.current, c.asset)
		if err != nil {
			t.Fatalf("checkUpdate(%q, %q): %v", c.current, c.asset, err)
		}
		if got.Available != c.available || got.Latest != "0.3.2" || got.URL != srv.URL+c.url {
			t.Errorf("checkUpdate(%q, %q) = %+v, want available=%v url=%s", c.current, c.asset, got, c.available, c.url)
		}
	}
	if _, err := checkUpdate(context.Background(), "0.3.1", "Busy.dmg"); err == nil {
		t.Error("checkUpdate with the asset unavailable: no error")
	}
	version = "<html>not a version</html>"
	if _, err := checkUpdate(context.Background(), "0.3.1", ""); err == nil {
		t.Error("checkUpdate with no VERSION to read: no error")
	}
}
