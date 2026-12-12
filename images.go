package main

// Container image updates. For each container Muster knows (from a host's report
// or from Portainer) it compares the digest the container runs with the digest
// its registry serves for the same tag today. A newer one is a low finding on the
// host or stack, "Update available: <container>". Registries are asked with a
// HEAD request (Docker Hub doesn't count those against its pull limit), the
// anonymous token flow every registry speaks, and answers are kept for six hours
// unless you ask for a fresh check. Images pinned by digest, built locally or
// never pulled from a registry have no tag to compare and show as unknown.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

const imageSchema = `CREATE TABLE IF NOT EXISTS image_checks (ref TEXT PRIMARY KEY, digest TEXT NOT NULL DEFAULT '', checked INTEGER NOT NULL, err TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS image_versions (digest TEXT PRIMARY KEY, version TEXT NOT NULL DEFAULT '');`

const imageCacheLife = 6 * time.Hour

type imageRef struct{ Registry, Repo, Tag string }

func (r imageRef) String() string { return r.Registry + "/" + r.Repo + ":" + r.Tag }

// parseImage reads an image reference the way docker does. ok is false for a
// reference pinned by digest, which has nothing newer to find.
func parseImage(s string) (imageRef, bool) {
	s = strings.TrimSpace(s)
	if s == "" || strings.Contains(s, "@") || strings.HasPrefix(s, "sha256:") {
		return imageRef{}, false
	}
	name, tag := s, "latest"
	if i := strings.LastIndex(s, ":"); i > strings.LastIndex(s, "/") {
		name, tag = s[:i], s[i+1:]
	}
	reg := "registry-1.docker.io"
	parts := strings.SplitN(name, "/", 2)
	if len(parts) == 2 && (strings.ContainsAny(parts[0], ".:") || parts[0] == "localhost") {
		reg, name = parts[0], parts[1]
	}
	if reg == "docker.io" || reg == "index.docker.io" {
		reg = "registry-1.docker.io"
	}
	if reg == "registry-1.docker.io" && !strings.Contains(name, "/") {
		name = "library/" + name
	}
	return imageRef{Registry: reg, Repo: name, Tag: tag}, true
}

var registryClient = &http.Client{Timeout: 20 * time.Second}

// remoteDigest asks a registry which digest a tag points at now.
func remoteDigest(ctx context.Context, r imageRef) (string, error) {
	u := "https://" + r.Registry + "/v2/" + r.Repo + "/manifests/" + url.PathEscape(r.Tag)
	accept := "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.docker.distribution.manifest.v2+json, application/vnd.oci.image.manifest.v1+json"
	try := func(method, token string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, method, u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", accept)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		return registryClient.Do(req)
	}
	resp, err := try(http.MethodHead, "")
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	token := ""
	if resp.StatusCode == http.StatusUnauthorized {
		if token, err = registryToken(ctx, resp.Header.Get("WWW-Authenticate"), r.Repo); err != nil {
			return "", err
		}
		if resp, err = try(http.MethodHead, token); err != nil {
			return "", err
		}
		resp.Body.Close()
	}
	d := resp.Header.Get("Docker-Content-Digest")
	if resp.StatusCode == http.StatusOK && d == "" { // a few registries only say it on GET
		if resp, err = try(http.MethodGet, token); err != nil {
			return "", err
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		d = resp.Header.Get("Docker-Content-Digest")
	}
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return "", errors.New("the registry has no " + r.Tag + " tag")
	case resp.StatusCode != http.StatusOK:
		return "", fmt.Errorf("the registry answered %s", resp.Status)
	case d == "":
		return "", errors.New("the registry didn't say which digest the tag points at")
	}
	return d, nil
}

// registryToken gets an anonymous pull token from a Bearer challenge.
func registryToken(ctx context.Context, challenge, repo string) (string, error) {
	if !strings.HasPrefix(strings.ToLower(challenge), "bearer ") {
		return "", errors.New("the registry wants a login")
	}
	params := map[string]string{}
	for _, p := range strings.Split(challenge[7:], ",") {
		if k, v, ok := strings.Cut(strings.TrimSpace(p), "="); ok {
			params[strings.ToLower(k)] = strings.Trim(v, `"`)
		}
	}
	realm := params["realm"]
	if !strings.HasPrefix(realm, "https://") {
		return "", errors.New("the registry's token address isn't https")
	}
	q := url.Values{}
	if s := params["service"]; s != "" {
		q.Set("service", s)
	}
	scope := params["scope"]
	if scope == "" {
		scope = "repository:" + repo + ":pull"
	}
	q.Set("scope", scope)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, realm+"?"+q.Encode(), nil)
	if err != nil {
		return "", err
	}
	resp, err := registryClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var t struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&t) != nil {
		return "", fmt.Errorf("the registry refused an anonymous token (%s)", resp.Status)
	}
	return firstNonEmpty(t.Token, t.AccessToken), nil
}

// registryGet fetches a path under a repository, with an anonymous token when
// the registry asks for one.
func registryGet(ctx context.Context, r imageRef, path, accept string) (*http.Response, error) {
	u := "https://" + r.Registry + "/v2/" + r.Repo + path
	try := func(token string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		return registryClient.Do(req)
	}
	resp, err := try("")
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		return resp, err
	}
	resp.Body.Close()
	token, err := registryToken(ctx, resp.Header.Get("WWW-Authenticate"), r.Repo)
	if err != nil {
		return nil, err
	}
	return try(token)
}

// remoteVersion reads the version label of the image a digest names (the
// linux/amd64 one of a multi-platform image), or "" when it has none.
func remoteVersion(ctx context.Context, r imageRef, digest string) string {
	accept := "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.docker.distribution.manifest.v2+json, application/vnd.oci.image.manifest.v1+json"
	var m struct {
		Manifests []struct {
			Digest   string `json:"digest"`
			Platform struct {
				OS           string `json:"os"`
				Architecture string `json:"architecture"`
			} `json:"platform"`
		} `json:"manifests"`
		Config struct {
			Digest string `json:"digest"`
		} `json:"config"`
	}
	get := func(path, accept string, out any) bool {
		resp, err := registryGet(ctx, r, path, accept)
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		return resp.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out) == nil
	}
	if !get("/manifests/"+digest, accept, &m) {
		return ""
	}
	if m.Config.Digest == "" {
		pick := ""
		for _, x := range m.Manifests {
			if x.Platform.OS == "linux" && x.Platform.Architecture == "amd64" {
				pick = x.Digest
			}
		}
		if pick == "" || !get("/manifests/"+pick, accept, &m) || m.Config.Digest == "" {
			return ""
		}
	}
	var cfg struct {
		Config struct {
			Labels map[string]string `json:"Labels"`
		} `json:"config"`
	}
	if !get("/blobs/"+m.Config.Digest, "", &cfg) {
		return ""
	}
	return cfg.Config.Labels["org.opencontainers.image.version"]
}

// ImageStatus is one container's update state.
type ImageStatus struct {
	Asset     string `json:"asset"`
	Container string `json:"container"`
	Image     string `json:"image"`
	Status    string `json:"status"` // available, current or unknown
	Why       string `json:"why,omitempty"`
	Checked   string `json:"checked,omitempty"`
	Current   string `json:"current,omitempty"` // the running image's version label
	Latest    string `json:"latest,omitempty"`  // the registry's newer image's version label, when it has one
	Digest    string `json:"digest,omitempty"`  // the registry's digest for the tag
}

// imageFacts is what the asset keeps: each container's status, by name.
type imageFacts map[string]ImageStatus

// containersOf is every container Muster knows on an asset, from its own report
// or from Portainer.
func (s *Store) containersOf(as Asset) []Container {
	var out []Container
	var hf HostFacts
	if _, ok := s.facts(as.ID, "ssh", &hf); ok {
		out = append(out, hf.Containers...)
	}
	var sf StackFacts
	if _, ok := s.facts(as.ID, "portainer", &sf); ok && as.Kind == "stack" {
		out = append(out, sf.Containers...)
	}
	return out
}

var imageCheckLock sync.Mutex

// checkImages checks containers for newer images: all of them, one asset's, or
// one container's. force skips the six-hour cache.
func (a *App) checkImages(ctx context.Context, force bool, onlyAsset, onlyContainer string) []ImageStatus {
	imageCheckLock.Lock()
	defer imageCheckLock.Unlock()
	asked := map[string]struct {
		digest string
		err    error
	}{}
	remote := func(r imageRef) (string, error) {
		key := r.String()
		if v, ok := asked[key]; ok {
			return v.digest, v.err
		}
		var d, e string
		var at int64
		if !force && a.st.db.QueryRow(`SELECT digest, err, checked FROM image_checks WHERE ref=?`, key).Scan(&d, &e, &at) == nil && now()-at < int64(imageCacheLife/time.Second) {
			var err error
			if e != "" {
				err = errors.New(e)
			}
			asked[key] = struct {
				digest string
				err    error
			}{d, err}
			return d, err
		}
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		dig, err := remoteDigest(cctx, r)
		cancel()
		msg := ""
		if err != nil {
			msg = err.Error()
		}
		_, _ = a.st.exec(`INSERT OR REPLACE INTO image_checks(ref, digest, checked, err) VALUES(?,?,?,?)`, key, dig, now(), msg)
		asked[key] = struct {
			digest string
			err    error
		}{dig, err}
		return dig, err
	}
	out := []ImageStatus{}
	for _, as := range a.st.assets() {
		if onlyAsset != "" && !strings.EqualFold(as.Name, onlyAsset) {
			continue
		}
		cs := a.st.containersOf(as)
		if len(cs) == 0 {
			continue
		}
		prev := imageFacts{}
		a.st.facts(as.ID, "images", &prev)
		next := imageFacts{}
		for _, c := range cs {
			if onlyContainer != "" && !strings.EqualFold(c.Name, onlyContainer) {
				if p, ok := prev[c.Name]; ok {
					next[c.Name] = p
				}
				continue
			}
			st := ImageStatus{Asset: as.Name, Container: c.Name, Image: c.Image, Status: "unknown", Checked: ts(now()), Current: c.Version}
			ref, ok := parseImage(c.Image)
			switch {
			case !ok:
				st.Why = "pinned to a digest"
			case c.Digests == "":
				st.Why = "built here or never pulled from a registry"
			default:
				d, err := remote(ref)
				if err != nil {
					st.Why = err.Error()
				} else if strings.Contains(c.Digests, d) {
					st.Status = "current"
				} else {
					st.Status = "available"
					st.Why = "the registry has a newer " + ref.Tag
					st.Latest = a.imageVersion(ctx, ref, d)
				}
				st.Digest = d
			}
			next[c.Name] = st
			out = append(out, st)
		}
		a.st.saveFacts(as.ID, "images", next)
		var specs []Spec
		for name, st := range next {
			if st.Status == "available" {
				specs = append(specs, Spec{Key: "img:" + name, Category: "app", Severity: "low", Title: "Update available: " + name, Detail: st.Image})
			}
		}
		_ = a.st.Reconcile(as, "images", specs)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Asset != out[j].Asset {
			return out[i].Asset < out[j].Asset
		}
		return out[i].Container < out[j].Container
	})
	return out
}

// imageVersion is remoteVersion, remembered by digest (a digest's labels never change).
func (a *App) imageVersion(ctx context.Context, r imageRef, digest string) string {
	var v string
	if a.st.db.QueryRow(`SELECT version FROM image_versions WHERE digest=?`, digest).Scan(&v) == nil {
		return v
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	v = remoteVersion(cctx, r, digest)
	cancel()
	_, _ = a.st.exec(`INSERT OR REPLACE INTO image_versions(digest, version) VALUES(?,?)`, digest, v)
	return v
}
