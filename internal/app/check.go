package app

// Check is the result of a connection check of an external system (mail delivery, central
// sign-in): the single steps in their order, and whether all of them went through.
type Check struct {
	At    int64       `json:"at"`
	OK    bool        `json:"ok"`
	Steps []CheckStep `json:"steps"`
}

// CheckStep is one step of a connection check; Key names it in the language pack.
type CheckStep struct {
	Key    string `json:"key"`
	OK     bool   `json:"ok"`
	Error  string `json:"error,omitempty"`  // key of the language pack
	Detail string `json:"detail,omitempty"` // what the server or service answered
	// Skipped marks a step the other side gave no usable answer to; it does not fail the check.
	Skipped bool `json:"skipped,omitempty"`
}
