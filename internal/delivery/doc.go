// Package delivery serves manifests and segments and tracks playback sessions
// (spec sections 5.6 and 10.2). Every media request belongs to a session:
// Service.Authorize finds or makes it, and Grant.Delivered counts what was
// sent. Counters are gathered in memory and written by Run, so that a segment
// does not cost a write.
package delivery
