package charger

import (
	"encoding/binary"
	"errors"
	"testing"
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEfacecQC45MaxPower(t *testing.T) {
	tests := []struct {
		mode string
		want int
	}{
		{mode: "dc", want: 50},
		{mode: "type2", want: 43},
	}

	for _, tc := range tests {
		charger := &EfacecQC45{mode: tc.mode}
		if got := charger.maxPowerKW(); got != tc.want {
			t.Errorf("mode %s: maxPowerKW()=%d, want %d", tc.mode, got, tc.want)
		}
	}
}

func TestEfacecQC45DCPermitFailClosed(t *testing.T) {
	c := &EfacecQC45{mode: "dc"}
	c.mu.Lock()
	if c.dcBudgetLocked() != 0 {
		t.Fatal("DC must start disabled")
	}
	c.requestedKw = 35
	c.pendingAt = time.Now()
	if c.dcBudgetLocked() != 0 {
		t.Fatal("MaxCurrent must not release power while disabled")
	}
	if c.freshPendingBudgetLocked(time.Now()) != 35 {
		t.Fatal("evcc MaxCurrent immediately before Enable must be accepted")
	}
	c.pendingAt = time.Now().Add(-qc45PendingPermitMaxAge - time.Second)
	if c.freshPendingBudgetLocked(time.Now()) != 0 {
		t.Fatal("stale MaxCurrent must not authorize power")
	}
	c.pendingAt = time.Now()
	c.evccEnabled = true
	if c.dcBudgetLocked() != 35 {
		t.Fatal("explicit evcc enable plus fresh request should permit 35kW")
	}
	c.evccEnabled = false
	c.lastOfferedKw = 35
	c.requestedKw = 0
	c.pendingAt = time.Time{}
	if c.dcBudgetLocked() != 0 {
		t.Fatal("evcc disabled must revoke DC power")
	}
	c.mu.Unlock()
}

func TestEfacecQC45CanResumeExplicitlyEnabledPreviousCurrent(t *testing.T) {
	c := &EfacecQC45{mode: "dc", lastOfferedKw: 20}
	// evcc may leave its offeredCurrent unchanged after Enable(false),
	// and consequently call Enable(true) without another MaxCurrent.
	c.mu.Lock()
	c.requestedKw = c.freshPendingBudgetLocked(time.Now())
	if c.requestedKw == 0 {
		c.requestedKw = c.lastOfferedKw
	}
	c.evccEnabled = true
	if c.dcBudgetLocked() != 20 {
		t.Fatalf("explicit re-enable should restore evcc-configured power, got %d", c.dcBudgetLocked())
	}
	c.mu.Unlock()

	fresh := &EfacecQC45{mode: "dc"}
	if fresh.lastOfferedKw != 0 {
		t.Fatal("a new driver must never inherit a QC45 power request")
	}
}

type qc45TestBus struct {
	t     *testing.T
	data  []byte
	err   error
	reads int
	idReg uint16
}

func (b *qc45TestBus) ReadHoldingRegisters(address, quantity uint16) ([]byte, error) {
	b.reads++
	if b.idReg != 0 {
		assert.Equal(b.t, b.idReg, address)
		assert.Equal(b.t, uint16(17), quantity)
	} else {
		assert.Equal(b.t, uint16(126), address)
		assert.Equal(b.t, uint16(9), quantity)
	}
	return b.data, b.err
}

func (b *qc45TestBus) WriteSingleRegister(uint16, uint16) ([]byte, error) {
	b.t.Fatal("reading SoC must never write a charging budget")
	return nil, nil
}

func qc45Snapshot(version, flags, connector, soc uint16) []byte {
	var data []byte
	for _, v := range []uint16{version, flags, connector, 27, 35, 27, 35, 27, soc} {
		data = binary.BigEndian.AppendUint16(data, v)
	}
	return data
}

func TestEfacecQC45Soc(t *testing.T) {
	bus := &qc45TestBus{t: t}
	c := newEfacecQC45(nil, bus, "dc")
	battery, ok := api.Cap[api.Battery](c)
	require.True(t, ok)
	assert.True(t, api.HasCap[api.Identifier](c))
	assert.True(t, api.HasCap[api.Meter](c))

	tests := []struct {
		name string
		data []byte
		want float64
	}{
		{"CCS charging", qc45Snapshot(1, 5, 2, 48), 48},
		{"disconnected with stale SoC", qc45Snapshot(1, 0, 0, 48), 0},
		{"CHAdeMO starting", qc45Snapshot(1, 1, 1, 1), 1},
		{"DC and AC active", qc45Snapshot(1, 15, 2, 100), 100},
		{"AC only", qc45Snapshot(1, 2, 2, 53), 0},
		{"no connector", qc45Snapshot(1, 1, 0, 53), 0},
		{"wrong connector", qc45Snapshot(1, 1, 3, 53), 0},
		{"waiting for SoC", qc45Snapshot(1, 1, 2, 0), 0},
		{"unknown schema", qc45Snapshot(2, 1, 2, 53), 0},
	}
	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			bus.data = tc.data
			got, err := battery.Soc()
			if tc.want == 0 {
				require.ErrorIs(t, err, api.ErrNotAvailable)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.want, got)
			assert.Equal(t, i+1, bus.reads)
		})
	}
}

func TestEfacecQC45SocErrors(t *testing.T) {
	bus := &qc45TestBus{t: t}
	battery, ok := api.Cap[api.Battery](newEfacecQC45(nil, bus, "dc"))
	require.True(t, ok)
	for _, data := range [][]byte{
		nil, make([]byte, 17), make([]byte, 19),
		qc45Snapshot(1, 1, 2, 101), qc45Snapshot(1, 1, 2, 65535),
	} {
		bus.data = data
		soc, err := battery.Soc()
		assert.Error(t, err)
		assert.Zero(t, soc)
	}

	bus.err = errors.New("connection lost")
	_, err := battery.Soc()
	assert.ErrorIs(t, err, bus.err)
}

func TestEfacecQC45Type2HasNoSoc(t *testing.T) {
	bus := &qc45TestBus{t: t}
	c := newEfacecQC45(nil, bus, "type2")
	assert.False(t, api.HasCap[api.Battery](c))
	assert.True(t, api.HasCap[api.Identifier](c))
	assert.Zero(t, bus.reads)
}

func TestEfacecQC45Identifier(t *testing.T) {
	for _, tc := range []struct {
		mode string
		reg  uint16
	}{
		{"dc", 146},
		{"type2", 163},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			bus := &qc45TestBus{t: t, idReg: tc.reg, data: make([]byte, 34)}
			id, ok := api.Cap[api.Identifier](newEfacecQC45(nil, bus, tc.mode))
			require.True(t, ok)
			const tag = "001234ABCDEF"
			binary.BigEndian.PutUint16(bus.data, uint16(len(tag)))
			copy(bus.data[2:], tag)
			got, err := id.Identify()
			require.NoError(t, err)
			assert.Equal(t, tag, got)

			binary.BigEndian.PutUint16(bus.data, 0)
			got, err = id.Identify()
			require.NoError(t, err)
			assert.Empty(t, got)
		})
	}
}
