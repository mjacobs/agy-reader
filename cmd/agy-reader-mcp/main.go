// Command agy-reader-mcp serves saved Antigravity sessions to MCP clients over
// stdin and stdout. It is a separate binary so that agy-reader itself does not
// link the MCP SDK.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mjacobs/agy-reader/internal/cli"
	"github.com/mjacobs/agy-reader/internal/mcp"
	"github.com/mjacobs/agy-reader/internal/mcpserver"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "agy-reader-mcp: %v\n", err)
		os.Exit(1)
	}
}

// run keeps stdout for the protocol: everything else goes to stderr.
func run() error {
	fs := flag.NewFlagSet("agy-reader-mcp", flag.ContinueOnError)
	var explicit cli.RootsFlag
	fs.Var(&explicit, "root", "Antigravity session root (repeatable; default: every store agy-reader finds)")
	showVersion := fs.Bool("version", false, "Print the version and exit")
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "Usage: agy-reader-mcp [--root=PATH]...\n\nServe saved Antigravity sessions, read-only, to an MCP client over stdin and stdout.\n\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if *showVersion {
		fmt.Println("agy-reader-mcp " + cli.Version())
		return nil
	}
	roots, problems, err := cli.ResolveRootsWithProblems(explicit)
	if err != nil {
		return err
	}
	for _, p := range problems {
		fmt.Fprintf(os.Stderr, "warning: cannot search for stores in %s\n", p)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	err = mcpserver.NewServer(mcp.NewStore(roots), cli.Version()).Run(ctx, &sdk.StdioTransport{})
	if ctx.Err() != nil {
		return nil
	}
	return err
}
