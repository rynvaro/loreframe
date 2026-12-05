// Package admission enforces the D7 section 9 shared totals across
// creator and player sessions: the retained session count, the
// concurrent model Run bound, and retained-byte admission
// accounting. It owns no session or Run state of its own: it counts
// reservations that the owning services admit and release. All
// methods are safe for concurrent use.
package admission
