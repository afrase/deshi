package servers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func kept(t *testing.T, s *Store, server Server) *Tools {
	t.Helper()
	all, err := s.Tools([]Server{server})
	must(t, err)
	return all[0]
}

func tools(name string) Tools {
	return Tools{About: "All about " + name, Tools: []Tool{
		{Name: name, Description: "Uses <" + name + ">", Schema: json.RawMessage(`{"type":"object","a":{"z":1,"b":"<&>"}}`)},
	}}
}

func TestKeptTools(t *testing.T) {
	s := newStore(t)
	oven := Server{Name: "oven", Source: s.Path(), Kind: Local, Command: "npx", Args: []string{"-y", madeUp}, Env: map[string]string{"KEY": madeUp}}
	garden := Server{Name: "garden", Source: s.Path(), Kind: Remote, URL: "https://garden.example?key=" + madeUp, Headers: map[string]string{"A": madeUp}}
	must(t, s.Save(oven))
	must(t, s.Save(garden))
	if got := kept(t, s, oven); got != nil {
		t.Errorf("got %+v", got)
	}
	must(t, s.KeepTools(oven, tools("bake")))
	must(t, s.KeepTools(garden, tools("dig")))
	must(t, s.KeepTools(oven, tools("fry")))
	if got, want := kept(t, New(s.home), oven), tools("fry"); !reflect.DeepEqual(got, &want) {
		t.Errorf("got %+v, want %+v", got, want)
	}

	path := filepath.Join(s.home, toolsName)
	for _, file := range []string{path, filepath.Join(s.home, saltName)} {
		if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, %v", file, info, err)
		}
		if strings.Contains(read(t, file), madeUp) {
			t.Errorf("the key is in %s", file)
		}
	}

	// The same list again changes nothing, not even the file.
	before, err := os.Stat(path)
	must(t, err)
	must(t, s.KeepTools(oven, tools("fry")))
	if after, err := os.Stat(path); err != nil || !os.SameFile(before, after) {
		t.Errorf("it was written again: %v", err)
	}

	// It is for the server as it is.
	for _, change := range []func(*Server){
		func(o *Server) { o.Command = "npm" },
		func(o *Server) { o.Args = []string{"-y"} },
		func(o *Server) { o.Args = []string{"-y " + madeUp} },
		func(o *Server) { o.Name = "stove" },
		func(o *Server) { o.Source = "/elsewhere" },
	} {
		other := oven
		change(&other)
		if got := kept(t, s, other); got != nil {
			t.Errorf("%+v has %+v", other, got)
		}
	}
	other := oven
	other.Env, other.Off, other.Timeout = nil, true, 5
	if kept(t, s, other) == nil {
		t.Error("the tools are gone with another env")
	}

	must(t, s.Remove("oven"))
	if kept(t, s, oven) != nil || kept(t, s, garden) == nil {
		t.Error("the wrong tools are gone")
	}
	wantError(t, s.KeepTools(Server{Name: "host"}, Tools{}), "of no file")
	big := tools("big")
	big.About = strings.Repeat("x", maxList)
	wantError(t, s.KeepTools(garden, big), "larger than")
}

// A file that is broken, or of another version, is no trouble: it is made anew.
func TestBrokenTools(t *testing.T) {
	s := newStore(t)
	must(t, s.Save(Server{Name: "oven", Kind: Local, Command: "a"}))
	oven := listed(t, s)[0]
	// The first form was kept as the server said it, and may have a key in it.
	must(t, s.KeepTools(oven, tools("of "+madeUp)))
	first := strings.Replace(read(t, filepath.Join(s.home, toolsName)), `{"form":2,`, `{"form":1,`, 1)
	for _, text := range []string{"{", `{"form": 3, "lists": 5}`, `{"form": 3, "lists": []}`, "[]", first} {
		write(t, filepath.Join(s.home, toolsName), text)
		if got := kept(t, s, oven); got != nil {
			t.Errorf("%s gave %+v", text, got)
		}
		must(t, s.KeepTools(oven, tools("bake")))
		if kept(t, s, oven) == nil {
			t.Errorf("after %s nothing is kept", text)
		}
	}
}

// What is of projects that are gone goes, and the oldest of too many.
func TestOldTools(t *testing.T) {
	s := newStore(t)
	folder := t.TempDir()
	server := func(i int) Server {
		return Server{Name: "oven", Source: filepath.Join(folder, strconv.Itoa(i)), Kind: Local, Command: "a"}
	}
	var lists []keptList
	for i := range maxLists + 2 {
		write(t, server(i).Source, "")
		mark, err := s.Mark(server(i))
		must(t, err)
		lists = append(lists, keptList{server(i).Source, "oven", mark, tools("bake")})
	}
	must(t, s.writeTools(lists))
	if kept(t, s, server(1)) != nil || kept(t, s, server(2)) == nil {
		t.Error("the wrong ones are kept")
	}
	must(t, os.Remove(server(9).Source))
	must(t, s.KeepTools(server(10), tools("fry")))
	if kept(t, s, server(9)) != nil || kept(t, s, server(8)) == nil {
		t.Error("the wrong ones are kept")
	}
	big := tools("big")
	big.About = strings.Repeat("x", maxList-1000)
	lists = nil
	for i := range 9 {
		mark, err := s.Mark(server(i + 20))
		must(t, err)
		lists = append(lists, keptList{server(i + 20).Source, "oven", mark, big})
	}
	must(t, s.writeTools(lists))
	if info, err := os.Stat(filepath.Join(s.home, toolsName)); err != nil || info.Size() > maxAllLists+1000 {
		t.Errorf("got %v, %v", info.Size(), err)
	}
	if kept(t, s, server(28)) == nil || kept(t, s, server(20)) != nil {
		t.Error("the wrong ones are kept")
	}
}

// A mark is the same in each program that has the folder, and says nothing
// without it.
func TestMark(t *testing.T) {
	s := newStore(t)
	oven := Server{Name: "oven", Kind: Local, Command: "a", Args: []string{"hunter2"}}
	marks := make([]string, 8)
	var all sync.WaitGroup
	for i := range marks {
		all.Go(func() {
			var err error
			if marks[i], err = New(s.home).Mark(oven); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	for _, m := range marks {
		if m != marks[0] || len(m) != 16 {
			t.Errorf("got %q", marks)
		}
	}
	other, err := newStore(t).Mark(oven)
	must(t, err)
	if other == marks[0] {
		t.Error("another folder gives the same mark")
	}
	write(t, filepath.Join(s.home, saltName), "short")
	if again, err := s.Mark(oven); err != nil || again == marks[0] {
		t.Errorf("a broken salt gave %q, %v", again, err)
	}
	must(t, os.Remove(filepath.Join(s.home, saltName)))
	must(t, os.Mkdir(filepath.Join(s.home, saltName), 0o700))
	if _, err := s.Mark(oven); err == nil {
		t.Error("a salt that can't be read gave no error")
	}
}

func TestAccount(t *testing.T) {
	s := newStore(t)
	account := func(name, url string) string {
		t.Helper()
		a, err := s.Account(Server{Name: name, Kind: Remote, URL: url})
		must(t, err)
		return a
	}
	first := account("garden", "https://me:"+madeUp+"@garden.example:8443/"+madeUp+"/mcp?key="+madeUp)
	if !strings.HasPrefix(first, "mcp garden https://garden.example:8443 ") || strings.Contains(first, madeUp) {
		t.Errorf("got %q", first)
	}
	a := account("garden", "https://garden.example/a")
	if a != account("garden", "https://garden.example/a") {
		t.Error("the same server has two accounts")
	}
	for _, other := range []string{
		account("garden", "https://garden.example/b"), account("garden", "http://garden.example/a"), account("bed", "https://garden.example/a"),
	} {
		if other == a {
			t.Errorf("another server has the same account %q", a)
		}
	}
	if _, err := s.Account(Server{Name: "oven", Kind: Local, Command: "a"}); err == nil {
		t.Error("a program has an account")
	}
}
