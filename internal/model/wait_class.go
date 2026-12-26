package model

// WaitClass says whether a wait is planned or stuck (SCENARIOS BR-9).
type WaitClass string

// The wait classes.
const (
	// WaitPlanned is a wait that ends by itself: behind an open PR, an open predecessor, a fix lane or a slot.
	WaitPlanned WaitClass = "planned"
	// WaitStuck is a wait nothing drives: it needs the owner or a dead predecessor, hold, pause or question cleared.
	WaitStuck WaitClass = "stuck"
)

// AllWaitClasses lists every WaitClass.
var AllWaitClasses = []WaitClass{WaitPlanned, WaitStuck}

// waitKindClass is the class of each wait kind; a kind whose driver can be missing is planned here and the
// constructor of the wait downgrades it to stuck.
var waitKindClass = map[WaitKind]WaitClass{
	WaitActivePR:      WaitPlanned,
	WaitParkedCeiling: WaitStuck,
	WaitProjectPaused: WaitStuck,
	WaitHold:          WaitStuck,
	WaitSlotsBusy:     WaitPlanned,
	WaitPredecessor:   WaitPlanned,
	WaitOwnerQuestion: WaitStuck,
	WaitFixLane:       WaitPlanned,
	WaitDuplicate:     WaitStuck,
	WaitModelQuota:    WaitPlanned,
	WaitHost:          WaitPlanned,
	WaitHostFull:      WaitPlanned,
}

// Class is the class of a wait of kind k; empty for a kind without a mapping.
func (k WaitKind) Class() WaitClass { return waitKindClass[k] }

// AllSkipKinds lists every SkipKind.
var AllSkipKinds = []SkipKind{SkipActivePR, SkipParkedCeiling, SkipHold, SkipFixLane, SkipHost, SkipHostFull}

// skipKindWait is the wait kind each skip kind shows as.
var skipKindWait = map[SkipKind]WaitKind{
	SkipActivePR:      WaitActivePR,
	SkipParkedCeiling: WaitParkedCeiling,
	SkipHold:          WaitHold,
	SkipFixLane:       WaitFixLane,
	SkipHost:          WaitHost,
	SkipHostFull:      WaitHostFull,
}

// WaitKind is the wait kind the skip shows as.
func (k SkipKind) WaitKind() WaitKind { return skipKindWait[k] }

// WaitClass is the class of the skip's wait: stuck when nothing drives the event that clears it, or when the holder
// it waits behind waits for the owner (AwaitsOwner; SCENARIOS BR-19, CH-112).
func (s Skip) WaitClass() WaitClass {
	if !s.Live || s.Reserved != "" || s.Wait.AwaitsOwner {
		return WaitStuck
	}
	return s.Kind.WaitKind().Class()
}
