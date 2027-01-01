package direct

import "bytes"

// SetProfile publishes the validated local settings. An empty display name
// keeps the nickname used when joining on devices without a system name.
func (s *Session) SetProfile(name string, picture []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if name != "" {
		s.opts.Name = name
	}
	if !bytes.Equal(s.opts.Avatar, picture) {
		s.photoRevision++
	}
	s.opts.Avatar = picture
	s.profileRevision++
	s.wake.send()
}
