package engine

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"github.com/afrase/deshi/internal/log"
	"github.com/afrase/deshi/internal/notes"
	"github.com/afrase/deshi/internal/view"
)

// CapabilityReport compares today's inventory with the notes retained at At.
// Incomplete means at least one source couldn't be read.
type CapabilityReport struct {
	At         int64              `json:"at"`
	Native     []string           `json:"native"`
	Skills     []SkillCapability  `json:"skills"`
	Servers    []ServerCapability `json:"servers"`
	Incomplete bool               `json:"incomplete,omitempty"`
}

// SkillCapability gives a skill in search order and what the model was told.
type SkillCapability struct {
	Name        string `json:"name"`
	File        string `json:"file"`
	Description string `json:"description"`
	Scope       string `json:"scope"`
	State       string `json:"state"`
	HiddenBy    string `json:"hidden_by,omitempty"`
	Display     string `json:"display"`
}

// ServerCapability omits the settings, which can contain credentials.
type ServerCapability struct {
	Name      string           `json:"name"`
	Scope     string           `json:"scope"`
	Transport string           `json:"transport"`
	State     string           `json:"state"`
	Auth      string           `json:"auth,omitempty"`
	Display   string           `json:"display"`
	Tools     []CapabilityTool `json:"tools"`
}

// CapabilityTool is a published definition. Treat its contents as untrusted.
type CapabilityTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Schema      json.RawMessage `json:"schema,omitempty"`
}

// Capabilities reads the current inventory without opening the chat,
// contacting MCP servers or connecting to a model.
func (h *Harness) Capabilities(ctx context.Context, id string) (CapabilityReport, error) {
	return h.capabilities(ctx, id, nil, 0)
}

// Capabilities also includes the host's tool definitions and the state of
// this chat's connections. Use zero for the latest record.
func (s *Session) Capabilities(ctx context.Context, at int64) (CapabilityReport, error) {
	return s.h.capabilities(ctx, s.id, s, at)
}

func (h *Harness) capabilities(ctx context.Context, id string, s *Session, at int64) (CapabilityReport, error) {
	rs, err := h.snapshot(ctx, id)
	if err != nil {
		return CapabilityReport{}, err
	}
	if at < 0 || at > int64(len(rs)) {
		return CapabilityReport{}, errors.New("no such record in the chat")
	}
	if at != 0 {
		rs = rs[:at]
	}
	first, _ := rs[0].Body.(log.Session)
	c := CapabilityReport{At: int64(len(rs))}
	for _, tool := range first.Offered() {
		c.Native = append(c.Native, tool.Name)
	}
	k := notes.KnownOn(rs)
	_, o, _ := view.Picked(rs)
	c.skills(h, first.Folder, k, min(notes.MaxSkillList, room(rs, o.Window)/8))
	if has(first.Offered(), mcp) {
		c.servers(ctx, h, first.Folder, k, s)
	}
	return c, ctx.Err()
}

func scope(project bool) string {
	if project {
		return "project"
	}
	return "user"
}

func (c *CapabilityReport) skills(h *Harness, folder string, k notes.Known, limit int) {
	found, places, err := h.skills.List(folder)
	c.Incomplete = err != nil || slices.ContainsFunc(places, func(p SkillPlace) bool { return p.Err != nil })
	omitted := map[string]bool{}
	for _, line := range notes.FitSkills(found, limit).Lines {
		omitted[line.File] = line.Label == ""
	}
	for _, f := range found {
		v := SkillCapability{Name: f.Name, File: f.File, Scope: scope(f.Place.Project), Description: f.Description,
			State: "available", HiddenBy: f.HiddenBy, Display: "unlisted"}
		switch {
		case f.Err != nil:
			v.State = "unavailable"
		case f.HiddenBy != "":
			v.State = "shadowed"
		case f.Off:
			v.State = "off"
		case f.OnlyUser:
			v.State = "manual"
		case f.OnlyModel:
			v.State = "model"
		}
		if f.HiddenBy == "" && f.Err == nil {
			switch state := k.Skills[f.Name]; {
			case state != "" && state == f.State:
				v.Display = cmp.Or(k.Display[f.Name], "listed")
			case state != "":
				v.Display = "changed"
			case omitted[f.File]:
				v.Display = "omitted"
			}
			delete(k.Skills, f.Name)
		}
		c.Skills = append(c.Skills, v)
	}
	for _, name := range slices.Sorted(maps.Keys(k.Skills)) {
		c.Skills = append(c.Skills, SkillCapability{Name: name, State: "absent", Display: cmp.Or(k.Display[name], "listed")})
	}
}

func (c *CapabilityReport) servers(ctx context.Context, h *Harness, folder string, k notes.Known, s *Session) {
	if s != nil {
		if given := s.servers.Load(); given != nil {
			for _, server := range *given {
				o, err := s.offerOf(ctx, server)
				state := "host"
				if err != nil {
					state = "unavailable"
					c.Incomplete = true
				}
				c.addServer(k, ServerCapability{Name: server.name, Scope: "host", State: state}, o)
			}
		}
	}
	states, err := h.MCPServers(folder)
	c.Incomplete = c.Incomplete || err != nil
	for _, st := range states {
		server := st.Server
		v := ServerCapability{Name: server.Name, Scope: scope(st.Project), Transport: string(server.Kind), State: string(st.How)}
		switch {
		case st.SignedIn:
			v.Auth = "saved sign-in"
		case server.SignsIn():
			v.Auth = "sign-in available"
		case server.Kind == MCPRemote:
			v.Auth = "authorization header"
		}
		o := offer{name: v.Name, tools: st.Tools, listed: st.Tools != nil, kept: true}
		if s != nil && s.hosts(v.Name) {
			v.State = "shadowed"
		} else if st.How == MCPNotChecked {
			if o.listed {
				v.State = "cached"
			}
			if live, ok := s.connected(server); ok {
				v.State = "connected"
				o = live
			}
		}
		if _, ok := k.Servers[v.Name]; ok && o.kept {
			o.entry, err = h.servers.Mark(server)
			c.Incomplete = c.Incomplete || err != nil
		}
		c.addServer(k, v, o)
	}
	for _, name := range slices.Sorted(maps.Keys(k.Servers)) {
		c.addServer(k, ServerCapability{Name: name, State: "absent"}, offer{})
	}
}

func (c *CapabilityReport) addServer(k notes.Known, v ServerCapability, o offer) {
	v.Display = "unlisted"
	if old, ok := k.Servers[v.Name]; ok && v.State != "shadowed" && v.State != string(MCPNotAllowed) {
		v.Display = cmp.Or(old.Display, "listed")
		if v.State != "absent" && (o.entry != old.Entry || !o.kept && o.isNews(old)) {
			v.Display = "changed"
		}
		delete(k.Servers, v.Name)
	}
	for _, t := range o.tools {
		v.Tools = append(v.Tools, CapabilityTool{t.Name, t.Description, slices.Clone(t.Schema)})
	}
	c.Servers = append(c.Servers, v)
}

// Inspect without extending an idle deadline or refreshing a tool list.
func (s *Session) connected(entry MCPServer) (offer, bool) {
	if s == nil {
		return offer{}, false
	}
	if shown := s.user.shown.Load(); shown != nil {
		for _, item := range *shown {
			if u, ok := item.ToolServer.(*userServer); ok && item.name == entry.Name {
				return u.currentOffer(entry)
			}
		}
	}
	return offer{}, false
}

func (u *userServer) currentOffer(entry MCPServer) (offer, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.conn == nil || u.entry.Source != entry.Source || !u.entry.Runs(entry) {
		return offer{}, false
	}
	select {
	case <-u.conn.Done():
		return offer{}, false
	default:
		return u.offer, true
	}
}
