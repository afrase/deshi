package servers

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/afrase/deshi/internal/orderedjson"
	"github.com/afrase/deshi/internal/project"
)

// fieldProjects is where the user's own file says which servers of a project are
// on and off: {"/home/ida/garden": {"pond": false}}. It is for this user alone,
// so it never gets into the project's file.
const fieldProjects = "projectServers"

// TurnProject turns a server of the project that folder is in on or off, for this
// user and in all worktrees of the repository. The project's file stays as it is.
// One that is off there can be turned on this way too.
func (s *Store) TurnProject(folder, home, name string, on bool) error {
	f, err := locate(folder, home)
	if err != nil {
		return err
	}
	defer f.close()
	if !f.there {
		return noServer(name)
	}
	_, entries, _, err := f.read()
	if err != nil {
		return err
	}
	entry := entries.Get(name)
	if entry == nil {
		return noServer(name)
	}
	shared, _ := projectFormat.parse(entry)
	return s.rewrite(func(whole, _ orderedjson.Object) (orderedjson.Object, error) {
		projects, key, names, err := s.choices(whole, f.key())
		if err != nil {
			return nil, err
		}
		if on && !shared.Off { // as the file has it
			names = drop(names, name)
		} else {
			raw, _ := orderedjson.Encode(on) // it can always be written
			names = names.With(name, raw)
		}
		if len(names) == 0 {
			projects = drop(projects, key)
		} else if projects, err = with(projects, key, names); err != nil {
			return nil, err
		}
		if len(projects) == 0 {
			return drop(whole, fieldProjects), nil
		}
		return with(whole, fieldProjects, projects)
	})
}

// choose puts into the servers of a project what the user has said of them.
func (s *Store) choose(project string, servers []Server) error {
	whole, _, err := s.read()
	var names orderedjson.Object
	if err == nil {
		_, _, names, err = s.choices(whole, project)
	}
	for i := range servers {
		server := &servers[i]
		if err != nil {
			if server.Err == nil {
				server.Err = fmt.Errorf("nobody knows if you have turned it off: %w", err)
			}
		} else if raw := names.Get(server.Name); raw != nil {
			server.Off = string(raw) == "false"
		}
	}
	return err
}

// choices gives what the user's file says of all projects, and of one: the name
// that it has there, and what is on and off in it.
func (s *Store) choices(whole orderedjson.Object, project string) (projects orderedjson.Object, key string, names orderedjson.Object, err error) {
	wrong := func(what string) error { return fmt.Errorf("%s can't be read: %s", s.Path(), what) }
	object := func(raw json.RawMessage) (orderedjson.Object, error) {
		if raw == nil || string(raw) == "null" {
			return nil, nil
		}
		return orderedjson.ParseObject(raw)
	}
	if projects, err = object(whole.Get(fieldProjects)); err != nil {
		return nil, "", nil, wrong(fmt.Sprintf("%q in it is not a JSON object", fieldProjects))
	}
	key = project
	if projects.Get(key) == nil {
		for _, p := range projects {
			if sameFolder(p.Name, project) {
				key = p.Name
			}
		}
	}
	if names, err = object(projects.Get(key)); err != nil {
		return nil, "", nil, wrong(fmt.Sprintf("%q in its %q is not a JSON object", key, fieldProjects))
	}
	for _, n := range names {
		if value := string(n.Value); value != "true" && value != "false" {
			return nil, "", nil, wrong(fmt.Sprintf("%q of %q in its %q has to be true or false", start(n.Name), key, fieldProjects))
		}
	}
	return projects, key, names, nil
}

// sameFolder is for paths without links. On most Macs they may still differ in
// their case.
func sameFolder(a, b string) bool {
	if !strings.EqualFold(a, b) {
		return false
	}
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}

// key names the project of the file: its folder. In a worktree it is the same
// folder in the main one, since that is the same project to the user.
func (f *projectFile) key() string {
	top := f.root.Name()
	below, err := filepath.Rel(top, filepath.Dir(f.path))
	if err != nil {
		return filepath.Dir(f.path)
	}
	return filepath.Join(project.MainWorktree(top), below)
}
