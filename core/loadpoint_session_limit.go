package core

import "github.com/evcc-io/evcc/api"

func (lp *Loadpoint) enforceSessionLimit() bool {
	limiter, ok := api.Cap[api.SessionLimiter](lp.charger)
	if !ok {
		return false
	}

	hold, err := limiter.EnforceSessionLimit(lp.GetStatus())
	if err != nil {
		lp.log.ERROR.Printf("session limit: %v", err)
	}
	if !hold {
		return false
	}

	// The charger may still be delivering power on the first update after
	// a restart, when the cached enabled flag is false.
	if !lp.enabled && lp.charging() {
		err = lp.charger.Enable(false)
	} else {
		err = lp.setLimit(0)
	}
	if err != nil {
		lp.log.ERROR.Printf("disable expired session: %v", err)
	}
	return true
}
