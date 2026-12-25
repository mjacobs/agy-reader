package mcp

import sdk "github.com/modelcontextprotocol/go-sdk/mcp"

// NewServer is mcpserver.NewServer, set by the external test package: mcpserver
// imports this package, so the tests in this package cannot import it.
var NewServer func(store *Store, version string) *sdk.Server
