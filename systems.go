package steward

import "github.com/liliang-cn/steward/internal/systems"

// Systems keeps what is known about the systems the users look after: their setup,
// what people said about them, and a daily check. Give it to WebOptions, and run its
// Run for the checks.
type (
	Systems        = systems.Store
	SystemsOptions = systems.Options
	// SystemGet reads from a system. It cannot change one.
	SystemGet      = systems.Get
	SystemSnapshot = systems.Snapshot
	SystemFact     = systems.Fact
	SystemPlace    = systems.Place
	SystemItem     = systems.Item
	SystemCopy     = systems.Copy
	SystemTable    = systems.Table
	SystemProblem  = systems.Problem
)

// OpenSystems opens the systems saved in o.Dir.
func OpenSystems(o SystemsOptions) (*Systems, error) { return systems.Open(o) }
