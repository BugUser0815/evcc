package api

// FullChargeStopper can end a card transaction independently of a charging pause.
// The loadpoint calls it serially, including on disconnect. An empty identifier
// or zero SoC means that no usable reading is available in this cycle.
type FullChargeStopper interface {
	// StopOnFull returns true while normal control must not restart this session.
	StopOnFull(status ChargeStatus, identifier string, soc float64) (bool, error)
}

// FullChargePoller waits for a delayed vehicle reading after current has stopped.
type FullChargePoller interface {
	PollForFullCharge(identifier string) bool
}
