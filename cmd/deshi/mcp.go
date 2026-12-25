package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/afrase/deshi"
)

// mcpServers lists the MCP servers for a chat in the current folder, checks
// them, or has the user sign in or out.
func mcpServers(ctx context.Context, args []string, std streams) (err error) {
	what := ""
	if len(args) > 0 {
		what, args = args[0], args[1:]
	}
	switch what {
	case "list", "check", "login", "logout":
	case "-h", "-help", "--help":
		return flag.ErrHelp
	default:
		return wrong("after mcp comes list, check, login or logout")
	}
	var names []string
	if what != "list" && len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		names, args = args[:1], args[1:]
	}
	if err := parse(flag.NewFlagSet("deshi mcp "+what, flag.ContinueOnError), args); err != nil {
		return err
	}
	if len(names) == 0 && (what == "login" || what == "logout") {
		return wrong("after mcp " + what + " comes the name of a server")
	}
	folder, err := os.Getwd()
	if err != nil {
		return err
	}
	harness, err := newHarness("")
	if err != nil {
		return err
	}
	defer func() {
		within, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		err = errors.Join(err, harness.Close(within))
	}()
	switch what {
	case "list":
		return listServers(harness, folder, std)
	case "login":
		return signIn(ctx, harness, folder, names[0], std)
	case "logout":
		if err := harness.SignOut(ctx, folder, names[0]); err != nil {
			return err
		}
		say(std.err, "You are signed out of "+names[0]+".")
		return nil
	default:
		return checkServers(ctx, harness, folder, names, std)
	}
}

func listServers(harness *deshi.Harness, folder string, std streams) error {
	states, err := harness.MCPServers(folder)
	if err == nil && len(states) == 0 {
		say(std.err, "There is no MCP server yet: mcp.json in deshi's folder names yours, and .mcp.json those of a project.")
	}
	for _, s := range states {
		if _, failed := fmt.Fprintf(std.out, "%s\n  %s\n  from: %s\n  state: %s\n", plain(s.Server.Name), plain(placeOf(s.Server)), plain(s.Server.Source), plain(stateOf(s))); failed != nil {
			return failed
		}
	}
	return err
}

// placeOf says where a server is. What is typed in arguments and in the rest of
// an address may be a key.
func placeOf(s deshi.MCPServer) string {
	switch {
	case s.Command != "" && len(s.Args) > 0:
		return "program: " + s.Command + " ..."
	case s.Command != "":
		return "program: " + s.Command
	}
	u, err := url.Parse(s.URL)
	if err != nil || u.Host == "" {
		return "address: see the file"
	}
	place := "address: " + u.Scheme + "://" + u.Host
	if strings.Trim(u.Path, "/") != "" || u.RawQuery != "" {
		place += "/..."
	}
	return place
}

func stateOf(s deshi.MCPState) string {
	tools := fmt.Sprintf("%d tools", len(s.Tools))
	if len(s.Tools) == 1 {
		tools = "1 tool"
	}
	switch s.How {
	case deshi.MCPOK:
		return "ok, " + tools
	case deshi.MCPNotChecked:
		if s.Tools == nil {
			return "on, never reached"
		}
		return "on, " + tools + " when it was last reached"
	case deshi.MCPFailed, deshi.MCPNeedsSignIn:
		return string(s.How) + ": " + s.Err.Error()
	default:
		return string(s.How)
	}
}

func checkServers(ctx context.Context, harness *deshi.Harness, folder string, names []string, std streams) error {
	states, err := harness.CheckMCPServers(ctx, folder, names...)
	if ctx.Err() != nil {
		return err
	}
	bad := 0
	for _, s := range states {
		if s.Err != nil {
			bad++
		}
		if _, failed := fmt.Fprintf(std.out, "%s: %s\n", plain(s.Server.Name), plain(stateOf(s))); failed != nil {
			return failed
		}
	}
	switch {
	case err != nil:
		return err
	case bad == 1:
		return errors.New("one server can't be used")
	case bad > 1:
		return fmt.Errorf("%d servers can't be used", bad)
	case len(states) == 0:
		say(std.err, "There is no MCP server in "+filepath.Base(folder)+" or in deshi's folder.")
	}
	return nil
}
