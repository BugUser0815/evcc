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

	// A paused vehicle may resume on its own if the station was enabled
	// externally while the cached enabled flag is false.
	if lp.enabled {
		err = lp.setLimit(0)
	} else if lp.charging() {
		err = lp.charger.Enable(false)
	} else {
		var enabled bool
		enabled, err = lp.charger.Enabled()
		if err == nil && enabled {
			err = lp.charger.Enable(false)
		}
	}
	if err != nil {
		lp.log.ERROR.Printf("disable expired session: %v", err)
	}
	return true
}
