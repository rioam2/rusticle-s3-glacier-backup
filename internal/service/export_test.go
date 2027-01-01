package service

// Uploads is what rustic's log said so far, for tests that compare it with what a server got.
func (s *Service) Uploads() (arrived, failed int64) {
	return s.rustic.uploads.arrived.Load(), s.rustic.uploads.failed.Load()
}

// CheckProgress looks at the running backup right away, for tests that can't wait for the next look.
func (s *Service) CheckProgress() { s.checkProgress() }
