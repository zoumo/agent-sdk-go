// SPDX-License-Identifier: Apache-2.0

package claude

// MaxFrameBytes returns the immutable outbound JSON frame byte limit for this
// Session's underlying connection, or 0 if unavailable.
func (s *Session) MaxFrameBytes() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	c := s.client
	s.mu.Unlock()
	if c == nil {
		return 0
	}
	return c.opts.Limits.FrameBytes
}
