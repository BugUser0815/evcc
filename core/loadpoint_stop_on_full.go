package core

import (
	"strings"

	"github.com/evcc-io/evcc/api"
)

func (lp *Loadpoint) stopOnFull(id string, measured float64, source api.Vehicle) bool {
	stopper, ok := api.Cap[api.FullChargeStopper](lp.charger)
	if !ok {
		return false
	}

	// A charger with direct SoC must never fall back to a vehicle cloud value.
	if api.HasCap[api.Battery](lp.charger) {
		if source != nil {
			measured = 0
		}
	} else if !lp.matchesFullChargeVehicle(id, source) {
		measured = 0
	}
	if !(measured > 0 && measured <= 100) {
		measured = 0
	}

	hold, err := stopper.StopOnFull(lp.GetStatus(), id, measured)
	if err != nil {
		lp.log.ERROR.Printf("stop on full charge: %v", err)
	}
	if hold && lp.enabled {
		// In particular, syncCharger must not re-enable a still closing session.
		lp.setAndPublishEnabled(false)
		lp.chargerSwitched = lp.clock.Now()
		lp.offeredCurrent = 0
		lp.bus.Publish(evChargeCurrent, float64(0))
		lp.stopWakeUpTimer()
	}
	return hold
}

func (lp *Loadpoint) matchesFullChargeVehicle(id string, source api.Vehicle) bool {
	if id == "" || source == nil || source != lp.GetVehicle() {
		return false
	}
	matches := func(v api.Vehicle) bool {
		for _, candidate := range v.Identifiers() {
			if strings.EqualFold(id, candidate) {
				return true
			}
		}
		return false
	}
	if !matches(source) {
		return false
	}
	for _, v := range lp.coordinatedVehicles() {
		if v != source && matches(v) {
			return false
		}
	}
	return true
}
