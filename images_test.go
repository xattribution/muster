package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseImage(t *testing.T) {
	for in, want := range map[string]string{
		"nginx":                         "registry-1.docker.io/library/nginx:latest",
		"lscr.io/linuxserver/sonarr":    "lscr.io/linuxserver/sonarr:latest",
		"ghcr.io/a/b:1.2":               "ghcr.io/a/b:1.2",
		"localhost:5000/x:dev":          "localhost:5000/x:dev",
		"portainer/portainer-ce:2.27.0": "registry-1.docker.io/portainer/portainer-ce:2.27.0",
	} {
		r, ok := parseImage(in)
		if !ok || r.String() != want {
			t.Errorf("%s: %s %v", in, r, ok)
		}
	}
	if _, ok := parseImage("nginx@sha256:abc"); ok {
		t.Error("a pinned image has nothing newer")
	}
}

func TestImageUpdateChecks(t *testing.T) {
	var srv *httptest.Server
	heads := 0
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			if r.URL.Query().Get("scope") != "repository:team/app:pull" {
				http.Error(w, "scope", 400)
				return
			}
			w.Write([]byte(`{"token":"t0k"}`))
		case strings.HasPrefix(r.URL.Path, "/v2/team/app/manifests/"):
			if r.Header.Get("Authorization") != "Bearer t0k" {
				w.Header().Set("WWW-Authenticate", `Bearer realm="`+srv.URL+`/token",service="test",scope="repository:team/app:pull"`)
				w.WriteHeader(401)
				return
			}
			if strings.HasSuffix(r.URL.Path, "/sha256:new") { // the new image's manifest, for its version
				w.Write([]byte(`{"config":{"digest":"sha256:cfg"}}`))
				return
			}
			heads++
			w.Header().Set("Docker-Content-Digest", "sha256:new")
		case r.URL.Path == "/v2/team/app/blobs/sha256:cfg":
			w.Write([]byte(`{"config":{"Labels":{"org.opencontainers.image.version":"2.0"}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	old := registryClient
	registryClient = srv.Client()
	defer func() { registryClient = old }()
	host := strings.TrimPrefix(srv.URL, "https://")

	a := testApp(t)
	as, _ := a.st.ensureAsset("box", "linux", "Ubuntu", "internal", "")
	a.st.saveFacts(as.ID, "ssh", HostFacts{Containers: []Container{
		{Name: "app-old", Image: host + "/team/app:1", Digests: host + "/team/app@sha256:old"},
		{Name: "app-new", Image: host + "/team/app:1", Digests: host + "/team/app@sha256:new"},
		{Name: "built", Image: "mything:dev"},
	}})
	got := a.checkImages(context.Background(), true, "", "")
	st := map[string]string{}
	for _, s := range got {
		st[s.Container] = s.Status
		if s.Container == "app-old" && s.Latest != "2.0" {
			t.Errorf("the newer image's version: %q", s.Latest)
		}
	}
	if st["app-old"] != "available" || st["app-new"] != "current" || st["built"] != "unknown" {
		t.Fatalf("statuses: %+v", got)
	}
	if heads != 1 {
		t.Fatalf("the same tag should be asked once a run, asked %d times", heads)
	}
	fs := a.st.findings(`f.asset_id=? AND f.closed=0`, as.ID)
	if len(fs) != 1 || fs[0].Title != "Update available: app-old" {
		t.Fatalf("findings: %+v", fs)
	}
	// a cached check doesn't ask the registry again
	a.checkImages(context.Background(), false, "", "")
	if heads != 1 {
		t.Fatalf("the cache was skipped: %d", heads)
	}
	// once the container runs the new image, the finding closes
	a.st.saveFacts(as.ID, "ssh", HostFacts{Containers: []Container{{Name: "app-old", Image: host + "/team/app:1", Digests: host + "/team/app@sha256:new"}}})
	a.checkImages(context.Background(), false, "box", "app-old")
	if fs := a.st.findings(`f.asset_id=? AND f.closed=0`, as.ID); len(fs) != 0 {
		t.Fatalf("finding should close: %+v", fs)
	}
}
