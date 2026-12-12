package main

// Portainer, read with an API key (a read-only user's key is enough). For each
// environment Muster finds the Docker host it runs on among the assets it
// already has (by Docker's host name, then the environment's address, and for
// the local socket, the host Portainer itself runs on). Each stack becomes an
// asset under that host, with its containers; stacks are linked to Portainer as
// "managed by". Containers TrueNAS runs for its own apps (ix-*) are left to the
// TrueNAS connection, which already lists those apps.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

type StackFacts struct {
	Host       string      `json:"host"`
	Endpoint   string      `json:"endpoint"`
	EndpointID int         `json:"endpoint_id,omitempty"`
	Project    string      `json:"project,omitempty"` // the Compose project (the asset may be named "<project> stack")
	Portainer  string      `json:"portainer"`
	Managed    bool        `json:"managed"` // a Portainer stack, not just a compose project it can see
	Containers []Container `json:"containers"`
}

type PortainerFacts struct {
	Version   string   `json:"version"`
	Endpoints []string `json:"endpoints"`
	Stacks    int      `json:"stacks"`
}

func portainerGet(ctx context.Context, hc *http.Client, c *Conn, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.URL, "/")+"/api"+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-API-Key", c.Secret)
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("%s: %s %s", path, resp.Status, strings.TrimSpace(string(b)))
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(out)
}

type portainerEndpoint struct {
	ID        int    `json:"Id"`
	Name      string `json:"Name"`
	Type      int    `json:"Type"`
	URL       string `json:"URL"`
	Status    int    `json:"Status"`
	Snapshots []struct {
		DockerSnapshotRaw struct {
			Info struct {
				Name string `json:"Name"`
			} `json:"Info"`
		} `json:"DockerSnapshotRaw"`
	} `json:"Snapshots"`
}

type dockerContainer struct {
	Names   []string          `json:"Names"`
	Image   string            `json:"Image"`
	ImageID string            `json:"ImageID"`
	State   string            `json:"State"`
	Status  string            `json:"Status"`
	Labels  map[string]string `json:"Labels"`
	Ports   []struct {
		PublicPort  int    `json:"PublicPort"`
		PrivatePort int    `json:"PrivatePort"`
		Type        string `json:"Type"`
	} `json:"Ports"`
}

func collectPortainer(ctx context.Context, a *App, c *Conn) error {
	hc := pinnedClient(c)
	var status struct {
		Version string `json:"Version"`
	}
	if err := portainerGet(ctx, hc, c, "/status", &status); err != nil {
		return err
	}
	var eps []portainerEndpoint
	if err := portainerGet(ctx, hc, c, "/endpoints", &eps); err != nil {
		return err
	}
	var stacks []struct {
		Name       string `json:"Name"`
		EndpointID int    `json:"EndpointId"`
		Status     int    `json:"Status"`
	}
	_ = portainerGet(ctx, hc, c, "/stacks", &stacks) // a user who can't list stacks still sees containers

	// Portainer itself: a TrueNAS app or host asset of that name if there is
	// one, else an asset of its own under the host at its address
	u, _ := url.Parse(c.URL)
	home, _ := a.st.assetAt(u.Hostname())
	self := c.Name
	if as, ok := a.st.assetByName(c.Name); ok && as.Kind != "portainer" {
		self = as.Name
		if home == "" {
			home = as.Parent
		}
	} else {
		as, err := a.st.ensureAsset(c.Name, "portainer", "Portainer "+status.Version, c.Tier, home)
		if err != nil {
			return err
		}
		a.st.markSeen(as.ID)
		if err := a.st.Reconcile(as, "portainer", nil); err != nil {
			return err
		}
	}

	facts := PortainerFacts{Version: status.Version}
	for _, ep := range eps {
		if ep.Type != 1 && ep.Type != 2 { // Docker over socket or API, and the Docker agent
			continue
		}
		host := endpointHost(a.st, ep, home)
		facts.Endpoints = append(facts.Endpoints, ep.Name+" on "+firstNonEmpty(host, "an unknown host"))
		if ep.Status != 1 {
			continue
		}
		var cs []dockerContainer
		if err := portainerGet(ctx, hc, c, fmt.Sprintf("/endpoints/%d/docker/containers/json?all=1", ep.ID), &cs); err != nil {
			continue
		}
		managed := map[string]bool{}
		for _, s := range stacks {
			if s.EndpointID == ep.ID {
				managed[strings.ToLower(s.Name)] = true
			}
		}
		// registry digests and version label of each image, for update checks
		digests, versions := map[string]string{}, map[string]string{}
		for _, ct := range cs {
			if _, ok := digests[ct.ImageID]; ok || ct.ImageID == "" {
				continue
			}
			var img struct {
				RepoDigests []string `json:"RepoDigests"`
				Config      struct {
					Labels map[string]string `json:"Labels"`
				} `json:"Config"`
			}
			_ = portainerGet(ctx, hc, c, fmt.Sprintf("/endpoints/%d/docker/images/%s/json", ep.ID, url.PathEscape(ct.ImageID)), &img)
			digests[ct.ImageID] = strings.Join(img.RepoDigests, ",")
			versions[ct.ImageID] = img.Config.Labels["org.opencontainers.image.version"]
		}
		groups := map[string][]Container{}
		for _, ct := range cs {
			proj := ct.Labels["com.docker.compose.project"]
			if proj == "" || strings.HasPrefix(proj, "ix-") {
				continue
			}
			groups[proj] = append(groups[proj], Container{Name: strings.TrimPrefix(firstOf(ct.Names), "/"), Image: ct.Image, State: ct.State, Status: ct.Status, Ports: portList(ct), Digests: digests[ct.ImageID], ImageID: ct.ImageID, Version: versions[ct.ImageID], Compose: proj})
		}
		names := make([]string, 0, len(groups))
		for n := range groups {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, proj := range names {
			name := proj
			if ex, ok := a.st.assetByName(proj); ok && ex.Kind != "stack" {
				name = proj + " stack"
			}
			parent := host
			label := "Stack"
			if host != "" {
				label = "Stack on " + host
			}
			as, err := a.st.ensureAsset(name, "stack", label, "", parent)
			if err != nil {
				return err
			}
			list := groups[proj]
			sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
			var specs []Spec
			up := false
			for _, ct := range list {
				switch {
				case ct.State == "running" && strings.Contains(ct.Status, "unhealthy"):
					specs = append(specs, Spec{Key: "ct:unhealthy:" + ct.Name, Category: "app", Severity: "hygiene", Title: ct.Name + " is unhealthy", Detail: ct.Status})
				case ct.State == "restarting":
					specs = append(specs, Spec{Key: "ct:restarting:" + ct.Name, Category: "app", Severity: "hygiene", Title: ct.Name + " keeps restarting", Detail: ct.Status})
				}
				up = up || ct.State == "running"
			}
			if up {
				a.st.markSeen(as.ID)
			}
			if err := a.st.Reconcile(as, "portainer", specs); err != nil {
				return err
			}
			a.st.saveFacts(as.ID, "portainer", StackFacts{Host: host, Endpoint: ep.Name, EndpointID: ep.ID, Project: proj, Portainer: c.Name, Managed: managed[strings.ToLower(proj)], Containers: list})
			a.st.setEdges(as.Name, "portainer:"+c.Name, []Edge{{On: self, Why: "managed by", Detail: "Portainer environment " + ep.Name}})
			facts.Stacks++
		}
	}
	if as, ok := a.st.assetByName(self); ok {
		a.st.saveFacts(as.ID, "portainer", facts)
	}
	return nil
}

// endpointHost is the asset an environment's Docker runs on, or "".
func endpointHost(st *Store, ep portainerEndpoint, portainerHome string) string {
	if len(ep.Snapshots) > 0 {
		if n := ep.Snapshots[0].DockerSnapshotRaw.Info.Name; n != "" {
			if h, ok := st.assetAt(n); ok {
				return h
			}
		}
	}
	if strings.HasPrefix(ep.URL, "unix://") || strings.HasPrefix(ep.URL, "npipe://") {
		return portainerHome
	}
	if u, err := url.Parse(ep.URL); err == nil {
		if h, ok := st.assetAt(u.Hostname()); ok {
			return h
		}
	}
	return ""
}

func firstOf(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[0]
}

func portList(ct dockerContainer) string {
	var out []string
	seen := map[string]bool{}
	for _, p := range ct.Ports {
		if p.PublicPort == 0 {
			continue
		}
		s := fmt.Sprintf("%d->%d/%s", p.PublicPort, p.PrivatePort, p.Type)
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return strings.Join(out, ", ")
}
