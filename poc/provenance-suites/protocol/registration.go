package protocol

// EvidenceRegistration is an RM-local transaction fact about exact immutable
// evidence. It is not a target-side verified occurrence or lifecycle approval.
// Position is nil when neither mechanism nor policy requires registration.
// A later lifecycle admission reuses an earlier position without making first
// registration itself an authority-changing operation.
type EvidenceRegistration struct {
	Evidence EvidenceRef
	Position *LogPosition
	LeafHash Digest
}

// PreparedLifecycleMutation has completed every fallible check and preparation.
// Commit runs without external I/O inside the RM's serialized local mutation,
// after log appends have been prepared. It must be infallible and must not
// reenter the common registrar. Storage can implement this through a shared
// transaction; the PoC uses a short serialized in-memory commit.
type PreparedLifecycleMutation interface {
	Commit()
}
