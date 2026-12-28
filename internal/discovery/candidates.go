package discovery

import (
	"context"
	"os"
)

// Connections returns only candidates admitted by the existing root/log/socket
// ownership checks. It adds no cross-root or alternate credential authority.
func Connections(root string) []Connection {
	return ConnectionsContext(context.Background(), root)
}

// ConnectionsContext is Connections bound to ctx for daemon discovery probes.
func ConnectionsContext(ctx context.Context, root string) []Connection {
	var candidates []Connection
	if DetectSurface(root) == SurfaceCLI {
		if shared, ok, _ := SharedServerConnection(root); ok {
			candidates = append(candidates, shared)
		}
	}
	for _, conn := range discoverCLIConnections(root) {
		conn.Process = true
		if len(candidates) == 0 || !sameLocalEndpoint(conn.BaseURL, candidates[0].BaseURL) {
			candidates = append(candidates, conn)
		}
	}
	if len(candidates) == 0 {
		if conn, err := DiscoverConnectionContext(ctx, root); err == nil {
			candidates = append(candidates, conn)
		}
	}
	if token := os.Getenv("ANTIGRAVITY_CSRF_TOKEN"); token != "" {
		for i := range candidates {
			candidates[i].Token = token
		}
	}
	return candidates
}
