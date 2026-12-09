package mcp

import (
	"io/fs"

	"github.com/zoumo/agent-sdk-go/processenv"
)

// ResolveServers validates the declarations and returns operation-local copies
// with file references replaced by literal values. It reads each referenced
// file once per invocation. Re-run it when opening or resuming a Session to use
// current file contents.
//
// A nil filesystem reads absolute paths on the local host. Accept absolute
// paths only from callers trusted to read files as the SDK process. Supply a
// rooted filesystem such as os.Root.FS to restrict references to relative
// paths within that filesystem. Native MCP configuration carries the resolved
// values, so protect the native transport and diagnostics as needed.
func ResolveServers(servers []Server, files fs.FS) ([]Server, error) {
	if err := ValidateServers(servers); err != nil {
		return nil, err
	}
	resolved := CloneServers(servers)
	resolver := processenv.NewResolver(files)
	for index, server := range resolved {
		var err error
		if server.Transport == TransportStdio {
			resolved[index].Env, err = resolver.Resolve(processenv.EnvRules(), server.Env, server.EnvFrom)
			resolved[index].EnvFrom = nil
		} else {
			resolved[index].Headers, err = resolver.Resolve(headerRules(), server.Headers, server.HeadersFrom)
			resolved[index].HeadersFrom = nil
		}
		if err != nil {
			return nil, valueError(index, err)
		}
	}
	return resolved, nil
}
