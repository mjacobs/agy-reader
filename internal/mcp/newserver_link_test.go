package mcp_test

import (
	"github.com/mjacobs/agy-reader/internal/mcp"
	"github.com/mjacobs/agy-reader/internal/mcpserver"
)

func init() { mcp.NewServer = mcpserver.NewServer }
