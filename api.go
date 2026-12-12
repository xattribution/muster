package main

// Agent and script access: API tokens, the REST API and the MCP server.
//
//	REST   GET  /api/v1                 the tool catalog with input schemas
//	       GET  /api/v1/<tool>?k=v      a read tool, arguments as query parameters
//	       POST /api/v1/<tool>          any tool, arguments as a JSON object
//	MCP    POST /mcp                    Streamable HTTP, JSON responses
//	       muster mcp                   stdio, for `docker exec -i muster muster mcp`
//
// HTTP access needs `Authorization: Bearer mst_...`. A token is read-only or
// full access; only full access runs tools marked Write. Tokens are stored as
// SHA-256 hashes and shown once, when created.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

type APIToken struct {
	ID       int64
	Name     string
	Access   string // read or full
	Created  int64
	LastUsed int64
}

func (s *Store) createToken(name, access string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 60 {
		return "", errors.New("give the token a name, up to 60 characters")
	}
	if access != "read" && access != "full" {
		return "", errors.New("access is read or full")
	}
	tok := "mst_" + randToken(32)
	_, err := s.exec(`INSERT INTO api_tokens(name, hash, access, created) VALUES(?,?,?,?)`, name, sha(tok), access, now())
	return tok, err
}

func (s *Store) tokens() []APIToken {
	rows, err := s.db.Query(`SELECT id, name, access, created, last_used FROM api_tokens ORDER BY created`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []APIToken
	for rows.Next() {
		var t APIToken
		if rows.Scan(&t.ID, &t.Name, &t.Access, &t.Created, &t.LastUsed) == nil {
			out = append(out, t)
		}
	}
	return out
}

func (s *Store) revokeToken(id int64) { _, _ = s.exec(`DELETE FROM api_tokens WHERE id=?`, id) }

// tokenAccess returns "read" or "full" for a valid bearer token, or "".
func (s *Store) tokenAccess(tok string) string {
	if !strings.HasPrefix(tok, "mst_") {
		return ""
	}
	var id int64
	var access string
	if s.db.QueryRow(`SELECT id, access FROM api_tokens WHERE hash=?`, sha(tok)).Scan(&id, &access) != nil {
		return ""
	}
	_, _ = s.exec(`UPDATE api_tokens SET last_used=? WHERE id=?`, now(), id)
	return access
}

// bearer authenticates an API or MCP request. Failed attempts are rate limited per address.
func (a *App) bearer(w http.ResponseWriter, r *http.Request) (full bool, ok bool) {
	h := r.Header.Get("Authorization")
	tok, found := strings.CutPrefix(h, "Bearer ")
	access := ""
	if found {
		access = a.st.tokenAccess(strings.TrimSpace(tok))
	}
	if access == "" {
		if !a.logins.take("api:"+clientIP(r), 20, time.Minute) {
			w.Header().Set("Retry-After", "60")
			jsonErr(w, http.StatusTooManyRequests, "too many failed attempts")
			return false, false
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="muster"`)
		jsonErr(w, http.StatusUnauthorized, "a Muster API token is required: Authorization: Bearer mst_...")
		return false, false
	}
	return access == "full", true
}

func jsonOut(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func jsonErr(w http.ResponseWriter, code int, msg string) {
	jsonOut(w, code, map[string]string{"error": msg})
}

func toolList(full bool) []map[string]any {
	var out []map[string]any
	for _, t := range tools {
		if t.Write && !full {
			continue
		}
		out = append(out, map[string]any{"name": t.Name, "description": t.Description, "write": t.Write, "input_schema": t.schema()})
	}
	return out
}

func (a *App) apiIndex(w http.ResponseWriter, r *http.Request) {
	full, ok := a.bearer(w, r)
	if !ok {
		return
	}
	jsonOut(w, 200, map[string]any{"version": version, "access": map[bool]string{true: "full", false: "read"}[full], "tools": toolList(full)})
}

func (a *App) apiTool(w http.ResponseWriter, r *http.Request) {
	full, ok := a.bearer(w, r)
	if !ok {
		return
	}
	a.runToolHTTP(w, r, full)
}

// runToolHTTP runs the tool named in the path for the REST API and the phone channel.
func (a *App) runToolHTTP(w http.ResponseWriter, r *http.Request, full bool) {
	name := r.PathValue("tool")
	t, found := toolByName(name)
	if !found {
		jsonErr(w, http.StatusNotFound, "no tool named "+name)
		return
	}
	in := Args{}
	switch r.Method {
	case http.MethodGet:
		if t.Write {
			w.Header().Set("Allow", "POST")
			jsonErr(w, http.StatusMethodNotAllowed, name+" changes things: use POST")
			return
		}
		for k, v := range r.URL.Query() {
			in[k] = v[0]
		}
	case http.MethodPost:
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			jsonErr(w, http.StatusBadRequest, "couldn't read the body")
			return
		}
		if len(strings.TrimSpace(string(body))) > 0 {
			if err := json.Unmarshal(body, &in); err != nil {
				jsonErr(w, http.StatusBadRequest, "the body must be a JSON object")
				return
			}
		}
	}
	src := "the API"
	if deviceOf(r) != "" {
		src = "the phone app"
	}
	out, err := a.callTool(withSource(r.Context(), src), name, in, full)
	switch {
	case errors.Is(err, errForbidden):
		jsonErr(w, http.StatusForbidden, err.Error())
	case errors.As(err, new(errInput)):
		jsonErr(w, http.StatusBadRequest, err.Error())
	case err != nil:
		jsonErr(w, http.StatusInternalServerError, err.Error())
	default:
		jsonOut(w, 200, out)
	}
}

// ---- MCP ----

const mcpLatest = "2025-06-18"

var mcpVersions = map[string]bool{"2024-11-05": true, "2025-03-26": true, "2025-06-18": true, "2025-11-25": true}

type rpcReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcErr struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// mcpHandle answers one JSON-RPC message; nil means a notification with no reply.
func (a *App) mcpHandle(ctx context.Context, m rpcReq, full bool) map[string]any {
	reply := func(result any, e *rpcErr) map[string]any {
		if len(m.ID) == 0 {
			return nil
		}
		out := map[string]any{"jsonrpc": "2.0", "id": m.ID}
		if e != nil {
			out["error"] = e
		} else {
			out["result"] = result
		}
		return out
	}
	switch m.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(m.Params, &p)
		v := mcpLatest
		if mcpVersions[p.ProtocolVersion] {
			v = p.ProtocolVersion
		}
		return reply(map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "muster", "title": "Muster", "version": version},
			"instructions": "Muster tracks Jared's homelab: one posture number (the weighted share of assets inside their fix windows), findings with due dates, " +
				"quick-glance host state, a review queue and the Obsidian wiki sync. Start with posture or glance. To add a Linux host: run host_setup's text as root on the host, then add_connection with kind ssh. " +
				"Tiers: internet, core, internal. Read-only tokens see only read tools.",
		}, nil)
	case "ping":
		return reply(map[string]any{}, nil)
	case "tools/list":
		var list []map[string]any
		for _, t := range tools {
			if t.Write && !full {
				continue
			}
			list = append(list, map[string]any{"name": t.Name, "description": t.Description, "inputSchema": t.schema(),
				"annotations": map[string]any{"readOnlyHint": !t.Write, "destructiveHint": t.Name == "delete_connection", "openWorldHint": false}})
		}
		return reply(map[string]any{"tools": list}, nil)
	case "tools/call":
		var p struct {
			Name      string `json:"name"`
			Arguments Args   `json:"arguments"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return reply(nil, &rpcErr{-32602, "invalid params"})
		}
		if _, ok := toolByName(p.Name); !ok {
			return reply(nil, &rpcErr{-32602, "unknown tool: " + p.Name})
		}
		out, err := a.callTool(withSource(ctx, "MCP"), p.Name, p.Arguments, full)
		if err != nil {
			return reply(map[string]any{"isError": true, "content": []map[string]string{{"type": "text", "text": err.Error()}}}, nil)
		}
		b, _ := json.MarshalIndent(out, "", "  ")
		res := map[string]any{"content": []map[string]string{{"type": "text", "text": string(b)}}}
		if obj, isObj := out.(map[string]any); isObj {
			res["structuredContent"] = obj
		}
		return reply(res, nil)
	case "resources/list":
		return reply(map[string]any{"resources": []any{}}, nil)
	case "prompts/list":
		return reply(map[string]any{"prompts": []any{}}, nil)
	}
	if strings.HasPrefix(m.Method, "notifications/") {
		return nil
	}
	return reply(nil, &rpcErr{-32601, "method not found: " + m.Method})
}

func (a *App) mcpHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		jsonErr(w, http.StatusMethodNotAllowed, "this MCP server answers POST only, with JSON responses")
		return
	}
	full, ok := a.bearer(w, r)
	if !ok {
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		jsonErr(w, http.StatusBadRequest, "couldn't read the body")
		return
	}
	trim := strings.TrimSpace(string(body))
	if strings.HasPrefix(trim, "[") {
		var batch []rpcReq
		if json.Unmarshal(body, &batch) != nil {
			jsonOut(w, 400, map[string]any{"jsonrpc": "2.0", "id": nil, "error": rpcErr{-32700, "parse error"}})
			return
		}
		var out []map[string]any
		for _, m := range batch {
			if res := a.mcpHandle(r.Context(), m, full); res != nil {
				out = append(out, res)
			}
		}
		if len(out) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		jsonOut(w, 200, out)
		return
	}
	var m rpcReq
	if json.Unmarshal(body, &m) != nil {
		jsonOut(w, 400, map[string]any{"jsonrpc": "2.0", "id": nil, "error": rpcErr{-32700, "parse error"}})
		return
	}
	res := a.mcpHandle(r.Context(), m, full)
	if res == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	jsonOut(w, 200, res)
}

// mcpStdio serves MCP over stdin and stdout with full access: whoever can run
// the binary inside the container already controls Muster.
func (a *App) mcpStdio(ctx context.Context, in io.Reader, out io.Writer) error {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	enc := json.NewEncoder(out)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var m rpcReq
		if json.Unmarshal([]byte(line), &m) != nil {
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": nil, "error": rpcErr{-32700, "parse error"}})
			continue
		}
		if res := a.mcpHandle(ctx, m, true); res != nil {
			if err := enc.Encode(res); err != nil {
				return err
			}
		}
	}
	return sc.Err()
}

// ---- CLI ----

// cliApp opens the store for a command run beside the server (docker exec).
func cliApp(cfg Config) (*App, func(), error) {
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return nil, nil, err
	}
	st, err := openStore(dbPath(cfg))
	if err != nil {
		return nil, nil, err
	}
	return newApp(cfg, st, nil), func() { st.db.Close() }, nil
}

// callCmd runs `muster call <tool> [json]`. Without a JSON argument it reads the
// arguments from stdin, so a secret can be piped in without appearing in a
// command line or in the output.
func callCmd(cfg Config, args []string) error {
	if len(args) == 0 {
		var names []string
		for _, t := range tools {
			names = append(names, t.Name)
		}
		return fmt.Errorf("usage: muster call <tool> [json]; tools: %s", strings.Join(names, ", "))
	}
	in := Args{}
	var raw []byte
	if len(args) > 1 {
		raw = []byte(args[1])
	} else if st, _ := os.Stdin.Stat(); st != nil && st.Mode()&os.ModeCharDevice == 0 {
		raw, _ = io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
	}
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return errors.New("arguments must be a JSON object")
		}
	}
	a, done, err := cliApp(cfg)
	if err != nil {
		return err
	}
	defer done()
	out, err := a.callTool(withSource(context.Background(), "muster call"), args[0], in, true)
	if err != nil {
		return err
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
	return nil
}

func tokenCmd(cfg Config, args []string) error {
	a, done, err := cliApp(cfg)
	if err != nil {
		return err
	}
	defer done()
	usage := errors.New("usage: muster token create <name> [read|full] | muster token list | muster token revoke <name>")
	if len(args) == 0 {
		return usage
	}
	switch args[0] {
	case "create":
		if len(args) < 2 {
			return usage
		}
		access := "read"
		if len(args) > 2 {
			access = args[2]
		}
		tok, err := a.st.createToken(args[1], access)
		if err != nil {
			return err
		}
		fmt.Println(tok)
	case "list":
		for _, t := range a.st.tokens() {
			used := "never"
			if t.LastUsed > 0 {
				used = time.Unix(t.LastUsed, 0).Format("2006-01-02 15:04")
			}
			fmt.Printf("%s\t%s\tlast used %s\n", t.Name, t.Access, used)
		}
	case "revoke":
		if len(args) < 2 {
			return usage
		}
		n := 0
		for _, t := range a.st.tokens() {
			if t.Name == args[1] {
				a.st.revokeToken(t.ID)
				n++
			}
		}
		if n == 0 {
			return fmt.Errorf("no token named %q", args[1])
		}
		fmt.Println("revoked", args[1])
	default:
		return usage
	}
	return nil
}
