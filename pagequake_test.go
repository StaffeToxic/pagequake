package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func demoConfig(t *testing.T, base, mode string) *Config {
	t.Helper()
	c := &Config{BaseURL: base,
		List:   ListConfig{Path: "/" + mode + "/items", Items: "items", Style: "cursor", NextCursor: "next_cursor"},
		Create: CreateConfig{Path: "/items", Body: json.RawMessage(`{}`)},
		Delete: DeleteConfig{Path: "/items/{id}"}}
	if mode == "recent" {
		c.Update.Path = "/items/{id}"
	}
	if mode == "offset" {
		c.List.Style = "offset"
	}
	if err := c.normalize(); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestDemoModes(t *testing.T) {
	want := map[string]map[string]int{ // kind -> length of the minimal schedule
		"offset": {"LOST": 1, "DUPLICATE": 1},
		"keyset": {},
		"tie":    {"LOST": 0},
		"anchor": {"DUPLICATE": 1},
		"recent": {"LOST": 1},
	}
	for mode, kinds := range want {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			store := newDemoStore(5)
			before := slices.Clone(store.rows)
			srv := httptest.NewServer(demoHandler(store))
			defer srv.Close()
			rep, err := run(context.Background(), newClient(demoConfig(t, srv.URL, mode)), 2)
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]int{}
			for _, f := range rep.Findings {
				got[f.Kind] = len(f.Schedule)
			}
			if fmt.Sprint(got) != fmt.Sprint(kinds) {
				t.Errorf("findings = %v, want %v", got, kinds)
			}
			store.mu.Lock()
			defer store.mu.Unlock()
			if !slices.Equal(store.rows, before) || len(rep.Leaked) > 0 {
				t.Errorf("store changed: %v, want %v (leaked %v)", store.rows, before, rep.Leaked)
			}
		})
	}
}

func TestLoopAndMidWalkError(t *testing.T) {
	for _, tc := range []struct{ name, want string }{{"loop", "LOOP"}, {"gone", "ERROR"}} {
		t.Run(tc.name, func(t *testing.T) {
			store := newDemoStore(0)
			inner := demoHandler(store)
			deleted := false
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodDelete {
					deleted = true
				}
				if r.Method == http.MethodPost {
					deleted = false
				}
				if deleted && r.URL.Query().Get("cursor") != "" {
					if tc.name == "gone" {
						w.WriteHeader(http.StatusGone)
						return
					}
					fmt.Fprint(w, `{"items":[{"id":"x"}],"next_cursor":"same"}`)
					return
				}
				inner.ServeHTTP(w, r)
			}))
			defer srv.Close()
			rep, err := run(context.Background(), newClient(demoConfig(t, srv.URL, "keyset")), 1)
			if err != nil {
				t.Fatal(err)
			}
			if len(rep.Findings) != 1 || rep.Findings[0].Kind != tc.want {
				t.Errorf("findings = %+v, want one %s", rep.Findings, tc.want)
			}
		})
	}
}

func TestPageAndLinkStyles(t *testing.T) {
	const total = 7
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var page, limit int
		fmt.Sscan(r.URL.Query().Get("page"), &page)
		fmt.Sscan(r.URL.Query().Get("limit"), &limit)
		page = max(page, 1)
		ids := []map[string]any{}
		for i := (page - 1) * limit; i < min(page*limit, total); i++ {
			ids = append(ids, map[string]any{"id": i})
		}
		if page*limit < total {
			w.Header().Set("Link", fmt.Sprintf(`</x?page=1>; rel="first", </x?page=%d&limit=%d>; rel="next"`, page+1, limit))
		}
		_ = json.NewEncoder(w).Encode(ids)
	}))
	defer srv.Close()
	for _, style := range []string{"page", "link"} {
		c := &Config{BaseURL: srv.URL, List: ListConfig{Path: "/x", Style: style}, Delete: DeleteConfig{Path: "/{id}"}}
		if err := c.normalize(); err != nil {
			t.Fatal(err)
		}
		pages, err := newClient(c).walk(context.Background(), nil)
		if got := strings.Join(slices.Concat(pages...), ""); err != nil || got != "0123456" {
			t.Errorf("%s: got %q, %v", style, got, err)
		}
	}
}

func TestNextLinkCannotLeaveHost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Link", `<http://example.com/x>; rel="next"`)
		fmt.Fprint(w, `[{"id":1}]`)
	}))
	defer srv.Close()
	c := &Config{BaseURL: srv.URL, List: ListConfig{Path: "/x", Style: "link"}, Delete: DeleteConfig{Path: "/{id}"}}
	if err := c.normalize(); err != nil {
		t.Fatal(err)
	}
	if _, err := newClient(c).walk(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "leaves the host") {
		t.Errorf("err = %v", err)
	}
}

func TestRemoteHostRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	body := `{"base_url":"https://api.example.com","list":{"path":"/x","style":"page"},"delete":{"path":"/x/{id}"}}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := cli([]string{"run", path}, &out, &errb); code != 2 || !strings.Contains(errb.String(), "not loopback") {
		t.Errorf("code %d, stderr %q", code, errb.String())
	}
}

func writeConfig(t *testing.T, c *Config) string {
	t.Helper()
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestScanIsReadOnly(t *testing.T) {
	const repeat = `{"items":[{"id":1},{"id":1}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("scan sent %s", r.Method)
		}
		fmt.Fprint(w, repeat)
	}))
	defer srv.Close()
	c := &Config{BaseURL: srv.URL, List: ListConfig{Path: "/x", Items: "items", Style: "cursor", NextCursor: "next"}}
	var out, errb bytes.Buffer
	code := cli([]string{"scan", "-format", "markdown", writeConfig(t, c)}, &out, &errb)
	if code != 1 || !strings.Contains(out.String(), "### DUPLICATE") {
		t.Errorf("code %d, stdout %q, stderr %q", code, out.String(), errb.String())
	}
}

func TestScanStopsAtPageLimit(t *testing.T) {
	srv := httptest.NewServer(demoHandler(newDemoStore(50)))
	defer srv.Close()
	rep, pages, items, err := scan(context.Background(), newClient(demoConfig(t, srv.URL, "keyset")), 4)
	if err != nil || !rep.Truncated || pages != 4 || items != 12 || len(rep.Findings) != 0 {
		t.Errorf("rep %+v, pages %d, items %d, err %v", rep, pages, items, err)
	}
}

func TestThrottlingIsRetried(t *testing.T) {
	inner := demoHandler(newDemoStore(5))
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n++; n%2 == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		inner.ServeHTTP(w, r)
	}))
	defer srv.Close()
	rep, err := run(context.Background(), newClient(demoConfig(t, srv.URL, "keyset")), 1)
	if err != nil || len(rep.Findings) != 0 || len(rep.Leaked) != 0 {
		t.Errorf("rep %+v, err %v", rep, err)
	}
}

func TestVersionReportsTheReleaseTag(t *testing.T) {
	t.Cleanup(func() { version = "" })
	version = "v1.2.3"
	var out, errOut strings.Builder
	if code := cli([]string{"version"}, &out, &errOut); code != 0 || out.String() != "pagequake v1.2.3\n" {
		t.Fatalf("exit %d, output %q", code, out.String())
	}
	version = ""
	if versionText() == "" {
		t.Fatal("a build without a tag must still report something")
	}
}
