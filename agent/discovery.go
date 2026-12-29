package agent

// DiscoverOptions controls local CLI discovery, independently of any Core.
type DiscoverOptions struct {
	// PathOnly locates the executable without running a version command.
	PathOnly bool
}

// Installation describes a local CLI entry point. It does not attest to
// authentication, protocol support, or the identity of a future process.
type Installation struct {
	Executable string
	Version    string
}
