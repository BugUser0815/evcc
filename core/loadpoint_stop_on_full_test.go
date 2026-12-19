package core

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/benbjohnson/clock"
	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/coordinator"
	"github.com/evcc-io/evcc/core/soc"
	"github.com/evcc-io/evcc/util"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

type fullStopCharger struct {
	idCharger
	value float64
	hold  bool
	tag   string
}

func (c *fullStopCharger) StopOnFull(_ api.ChargeStatus, id string, value float64) (bool, error) {
	c.tag = id
	c.value = value
	return c.hold, nil
}

func TestStopOnFullRequiresExactVehicle(t *testing.T) {
	ctrl := gomock.NewController(t)
	active := api.NewMockVehicle(ctrl)
	active.EXPECT().Identifiers().Return([]string{"abcd1234", "other"}).AnyTimes()
	other := api.NewMockVehicle(ctrl)
	other.EXPECT().Identifiers().Return([]string{"abcd1234"}).AnyTimes()
	lp := NewLoadpoint(util.NewLogger("lp"), nil)
	c := new(fullStopCharger)
	lp.charger, lp.vehicle, lp.status = c, active, api.StatusC

	for _, tc := range []struct {
		id     string
		soc    float64
		source api.Vehicle
		want   float64
	}{
		{"ABCD1234", 100, active, 100},
		{"abcd1234", 99.99, active, 99.99},
		{"", 100, active, 0},
		{"guest", 100, active, 0},
		{"abcd", 100, active, 0},
		{"abcd1234", 100, other, 0},
		{"abcd1234", 100, nil, 0},
		{"abcd1234", math.NaN(), active, 0},
		{"abcd1234", math.Inf(1), active, 0},
		{"abcd1234", 101, active, 0},
	} {
		assert.False(t, lp.stopOnFull(tc.id, tc.soc, tc.source))
		assert.Equal(t, tc.want, c.value)
	}

	lp.coordinator = coordinator.NewAdapter(lp, coordinator.New(lp.log, []api.Vehicle{active, other}))
	assert.False(t, lp.stopOnFull("ABCD1234", 100, active))
	assert.Zero(t, c.value, "ambiguous vehicle mapping")
}

func TestStopOnFullUsesDirectSoc(t *testing.T) {
	ctrl := gomock.NewController(t)
	lp := NewLoadpoint(util.NewLogger("lp"), nil)
	c := new(fullStopCharger)
	lp.charger = &struct {
		*fullStopCharger
		api.Battery
	}{c, api.NewMockBattery(ctrl)}
	lp.vehicle = api.NewMockVehicle(ctrl)
	lp.status = api.StatusC
	lp.stopOnFull("CARD", 100, lp.vehicle)
	assert.Zero(t, c.value, "a fallback reading must not stop a DC session")
	lp.stopOnFull("CARD", 100, nil)
	assert.Equal(t, float64(100), c.value)

	lp.enabled, lp.offeredCurrent, c.hold = true, 16, true
	lp.wakeUpTimer = NewTimer()
	assert.True(t, lp.stopOnFull("CARD", 100, nil))
	assert.False(t, lp.enabled)
	assert.Zero(t, lp.offeredCurrent)
	assert.True(t, lp.stopOnFull("CARD", 0, nil))
}

func TestStopOnFullIgnoresEstimateAndStaleSoc(t *testing.T) {
	ctrl := gomock.NewController(t)
	v := api.NewMockVehicle(ctrl)
	v.EXPECT().Capacity().Return(10.0).AnyTimes()
	v.EXPECT().Features().AnyTimes()
	v.EXPECT().Identifiers().Return([]string{"CARD"}).AnyTimes()
	v.EXPECT().OnIdentified().AnyTimes()
	v.EXPECT().Soc().Return(99.0, nil).Times(2)
	v.EXPECT().Soc().Return(0.0, errors.New("unavailable"))
	c := new(fullStopCharger)
	lp := NewLoadpoint(util.NewLogger("lp"), nil)
	lp.charger, lp.vehicle, lp.status = c, v, api.StatusC
	lp.socEstimator = soc.NewEstimator(lp.log, v)
	lp.chargeRater = &Null{}
	lp.chargeTimer = &Null{}
	lp.chargeMeter = &Null{}
	initial := 99.0
	lp.socEstimator.Soc(&initial, 0)
	lp.energyMetrics.Update(0.2)
	lp.limitSoc = 100

	for _, want := range []float64{99, 99, 0} {
		measured, source := lp.publishSocAndRange()
		require.Same(t, v, source)
		assert.Equal(t, float64(100), lp.vehicleSoc)
		assert.False(t, lp.stopOnFull("CARD", measured, source))
		assert.Equal(t, want, c.value)
	}
}

func TestStopOnFullDefaultIsOff(t *testing.T) {
	lp := NewLoadpoint(util.NewLogger("lp"), nil)
	lp.charger = &idCharger{id: "CARD"}
	lp.vehicleSoc = 100
	lp.limitSoc = 100
	assert.False(t, lp.stopOnFull("CARD", 100, nil))
	assert.False(t, lp.LimitSocReached())
}

func TestStopOnFullRunsBeforeSyncAndFastCharge(t *testing.T) {
	ctrl := gomock.NewController(t)
	c := api.NewMockCharger(ctrl)
	c.EXPECT().Status().Return(api.StatusC, nil).Times(2)
	battery := api.NewMockBattery(ctrl)
	battery.EXPECT().Soc().Return(100.0, nil).Times(2)
	reader := api.NewMockIdentifier(ctrl)
	reader.EXPECT().Identify().Return("CARD", nil)
	reader.EXPECT().Identify().Return("", errors.New("read error"))
	stop := &fullStopCharger{hold: true}

	lp := NewLoadpoint(util.NewLogger("lp"), nil)
	lp.charger = &struct {
		api.Charger
		api.Battery
		api.Identifier
		api.FullChargeStopper
	}{c, battery, reader, stop}
	lp.chargeMeter, lp.chargeRater, lp.chargeTimer = &Null{}, &Null{}, &Null{}
	lp.status, lp.mode, lp.enabled = api.StatusC, api.ModeNow, true
	lp.wakeUpTimer = NewTimer()
	for _, expected := range []string{"CARD", ""} {
		lp.Update(0, 0, nil, nil, false, false, 0, nil, nil, nil)
		assert.Equal(t, expected, stop.tag)
		assert.Equal(t, float64(100), stop.value)
		assert.False(t, lp.enabled)
	}
}

type lateFullCharge struct{ idCharger }

func (c *lateFullCharge) PollForFullCharge(id string) bool { return id == "CARD" }

func TestStopOnFullPollAfterCharge(t *testing.T) {
	timer := clock.NewMock()
	lp := NewLoadpoint(util.NewLogger("lp"), nil)
	lp.charger = new(lateFullCharge)
	lp.clock, lp.status, lp.vehicleIdentifier = timer, api.StatusB, "CARD"
	lp.socUpdated = timer.Now()
	assert.False(t, lp.vehicleSocPollAllowed())
	timer.Add(time.Minute)
	assert.True(t, lp.vehicleSocPollAllowed())
	lp.vehicleIdentifier = "GUEST"
	assert.False(t, lp.vehicleSocPollAllowed())
	lp.status, lp.vehicleIdentifier = api.StatusA, "CARD"
	assert.False(t, lp.vehicleSocPollAllowed())
}
