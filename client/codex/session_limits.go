package codex

// MaxFrameBytes returns the immutable outbound JSON frame byte limit for this
// Session's underlying connection, or 0 if unavailable.
func (s *Session) MaxFrameBytes() int {
	if s == nil || s.client == nil {
		return 0
	}
	return s.client.limits.MaxFrameBytes
}
