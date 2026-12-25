package deshi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Why an address doesn't work is said once.
func TestAnAddressWithNobodyThere(t *testing.T) {
	b := larder(t, nil)
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	b.must(b.SaveMCPServer(MCPServer{Name: "shop", Kind: MCPRemote, URL: gone.URL + "/mcp"}))
	if s := b.states()[0]; s.How != MCPFailed || !strings.HasPrefix(s.Err.Error(), "shop can't be reached: dial tcp ") {
		t.Errorf("got %+v", s)
	}
}
