package minirun

import (
	"github.com/PithomLabs/miniapp-studio/kernel/journal"
	"github.com/PithomLabs/miniapp-studio/kernel/receipts"
)

// Miniapp-visible aliases (RU-A8): the few journal/receipt types
// compositions need in signatures, re-exported as Go type aliases —
// ONE canonical definition (these ARE journal.Key etc., not copies).
// Miniapps use these WITHOUT importing the store packages (the
// admission package rule denies those imports in handler files).
type (
	Key     = journal.Key
	Effect  = journal.Effect
	Attempt = journal.Attempt
)

// Journal state constants, mirrored for Miniapp-visible signatures.
const (
	StatePending    = journal.StatePending
	StateAttempting = journal.StateAttempting
	StateConfirmed  = journal.StateConfirmed
	StateFailed     = journal.StateFailed
	StateUnknown    = journal.StateUnknown
)

// Sentinel errors, mirrored for Miniapp-visible handling.
var (
	ErrNoEffect = journal.ErrNoEffect
	ErrFenced   = journal.ErrFenced
)

// Receipt aliases for outcome accessors.
type (
	ReceiptKey = receipts.Key
	Receipt    = receipts.Receipt
)
