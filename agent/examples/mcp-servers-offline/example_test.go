package main

import "fmt"

func Example() {
	if err := run(); err != nil {
		fmt.Println(err)
	}
	// Output:
	// validated 2 final MCP servers
	// local-tools transport=stdio
	// remote-tools transport=http
	// resume parameters validated with 2 servers
}
