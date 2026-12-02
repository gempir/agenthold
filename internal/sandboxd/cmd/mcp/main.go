// Command mcp runs the sandboxd platform MCP server on stdio for tests,
// avoiding building the full cmd/agenthold binary in test setup.
package main

import (
	"fmt"
	"os"

	"github.com/gempir/agenthold/internal/sandboxd"
)

func main() {
	if err := sandboxd.ServeMCP(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
