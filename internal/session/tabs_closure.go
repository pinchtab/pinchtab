package session

// TabsClosure reports what ending a session did to the tabs only it used: the ones
// closed, and the ones left open with the reason they were kept.
type TabsClosure struct {
	ClosedTabIDs []string  `json:"closedTabIds"`
	KeptTabs     []KeptTab `json:"keptTabs"`
}

type KeptTab struct {
	TabID  string `json:"tabId"`
	Reason string `json:"reason"`
}

func EmptyTabsClosure() TabsClosure {
	return TabsClosure{ClosedTabIDs: []string{}, KeptTabs: []KeptTab{}}
}
