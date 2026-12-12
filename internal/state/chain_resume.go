package state

// ResumableStop reports whether a chain stop leaves the chain resumable:
// interrupted, or provider_unavailable (ADR 0316). A resumable stop is kept
// in lastStop and never becomes the chain's endReason.
func ResumableStop(reason EndReason) bool {
	return reason == EndInterrupted || reason == EndProviderUnavailable
}

// Ended reports whether the chain has really ended. A chain saved by an
// older version with endReason provider_unavailable has not: it is resumable
// (ADR 0316).
func (c ChainState) Ended() bool {
	return c.EndReason != nil && !c.LegacyProviderStop()
}

// LegacyProviderStop reports whether the chain was saved by an older version
// that ended it provider_unavailable, a stop that is now resumable.
func (c ChainState) LegacyProviderStop() bool {
	return c.EndReason != nil && *c.EndReason == EndProviderUnavailable
}

// ReopenLegacyProviderStop turns an older version's provider_unavailable end
// into the resumable stop this version records: no endReason, lastStop
// provider_unavailable, and the run phase, the only phase a provider stop
// happens in. It reports whether it changed anything.
func (c *ChainState) ReopenLegacyProviderStop() bool {
	if !c.LegacyProviderStop() {
		return false
	}
	c.EndReason = nil
	stop := string(EndProviderUnavailable)
	c.LastStop = &stop
	c.Phase = "run"
	return true
}
