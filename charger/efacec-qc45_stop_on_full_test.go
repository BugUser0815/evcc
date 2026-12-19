package charger

import (
	"encoding/binary"
	"errors"
	"testing"
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/util"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fullChargeBus struct {
	t        *testing.T
	data     []byte
	readErr  error
	writeErr error
	writes   []uint16
}

func (b *fullChargeBus) ReadHoldingRegisters(address, quantity uint16) ([]byte, error) {
	assert.Equal(b.t, uint16(126), address)
	assert.Equal(b.t, uint16(37), quantity)
	return b.data, b.readErr
}

func (b *fullChargeBus) WriteSingleRegister(address, value uint16) ([]byte, error) {
	assert.Equal(b.t, uint16(110), address)
	b.writes = append(b.writes, value)
	return nil, b.writeErr
}

func stopSnapshot(connector, soc uint16, tag string) []byte {
	data := make([]byte, 74)
	copy(data, qc45Snapshot(1, 3, connector, soc))
	binary.BigEndian.PutUint16(data[18:], 42)
	binary.BigEndian.PutUint32(data[20:], 2000)
	binary.BigEndian.PutUint16(data[40:], uint16(len(tag)))
	copy(data[42:], tag)
	return data
}

func newFullChargeBus(t *testing.T, connector uint16) (*fullChargeBus, *qc45StopOnFull) {
	bus := &fullChargeBus{t: t, data: stopSnapshot(connector, 99, "CARD")}
	c := newEfacecQC45(util.NewLogger("qc45"), bus, "dc")
	c.evccEnabled, c.requestedKw = true, 30
	return bus, &qc45StopOnFull{charger: c, tags: []string{"CARD", "SECOND"}}
}

func TestEfacecQC45StopOnFull(t *testing.T) {
	for _, connector := range []uint16{1, 2} {
		bus, stop := newFullChargeBus(t, connector)
		assert.False(t, api.HasCap[api.FullChargeStopper](stop.charger))
		hold, err := stop.StopOnFull(api.StatusC, "CARD", 100)
		require.NoError(t, err)
		assert.False(t, hold, "a first potentially stale reading must not stop")

		hold, err = stop.StopOnFull(api.StatusC, "CARD", 99)
		require.NoError(t, err)
		assert.False(t, hold)
		assert.Empty(t, bus.writes)
		bus.data = stopSnapshot(connector, 100, "CARD")
		hold, err = stop.StopOnFull(api.StatusB, "CARD", 100)
		require.NoError(t, err)
		assert.True(t, hold)
		assert.False(t, stop.charger.evccEnabled)
		assert.Zero(t, stop.charger.dcBudgetLocked())
		hold, err = stop.StopOnFull(api.StatusC, "CARD", 99)
		require.NoError(t, err)
		assert.True(t, hold)
		assert.Equal(t, []uint16{0}, bus.writes)
		hold, err = stop.StopOnFull(api.StatusA, "", 0)
		require.NoError(t, err)
		assert.False(t, hold)
		hold, err = stop.StopOnFull(api.StatusC, "CARD", 100)
		require.NoError(t, err)
		assert.False(t, hold)
		assert.Len(t, bus.writes, 1)
	}
}

func TestEfacecQC45StopOnFullRejectsChangedSession(t *testing.T) {
	for _, tc := range []struct {
		name string
		id   string
		edit func([]byte)
	}{
		{"guest", "GUEST", nil},
		{"different allowed card", "SECOND", nil},
		{"missing id", "", nil},
		{"changed during read", "CARD", func(b []byte) { copy(b[42:], "DIFF") }},
		{"stale connector", "CARD", func(b []byte) { b[5] = 1 }},
		{"no DC transaction", "CARD", func(b []byte) { b[3] = 2 }},
		{"counter reset", "CARD", func(b []byte) { b[19] = 1 }},
		{"energy reset", "CARD", func(b []byte) { b[22] = 0 }},
		{"stale SoC", "CARD", func(b []byte) { b[17] = 99 }},
		{"bad tag length", "CARD", func(b []byte) { b[41] = 33 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bus, stop := newFullChargeBus(t, 2)
			_, err := stop.StopOnFull(api.StatusC, "CARD", 96)
			require.NoError(t, err)
			bus.data = stopSnapshot(2, 100, "CARD")
			if tc.edit != nil {
				tc.edit(bus.data)
			}
			hold, err := stop.StopOnFull(api.StatusC, tc.id, 100)
			require.NoError(t, err)
			assert.False(t, hold)
			assert.Empty(t, bus.writes)
		})
	}
}

func TestEfacecQC45StopOnFullErrors(t *testing.T) {
	bus, stop := newFullChargeBus(t, 2)
	_, err := stop.StopOnFull(api.StatusC, "CARD", 95)
	require.NoError(t, err)
	bus.readErr = errors.New("read error")
	hold, err := stop.StopOnFull(api.StatusC, "CARD", 100)
	assert.ErrorIs(t, err, bus.readErr)
	assert.False(t, hold)
	bus.readErr = nil
	bus.data = nil
	_, err = stop.StopOnFull(api.StatusC, "CARD", 100)
	require.Error(t, err)
	assert.Empty(t, bus.writes)

	bus.data = stopSnapshot(2, 100, "CARD")
	bus.writeErr = errors.New("write error")
	hold, err = stop.StopOnFull(api.StatusC, "CARD", 100)
	assert.ErrorIs(t, err, bus.writeErr)
	assert.True(t, hold)
	assert.Zero(t, stop.charger.dcBudgetLocked())
	assert.Equal(t, []uint16{0}, bus.writes)
	stop.requestedAt = time.Now().Add(-time.Minute)
	hold, err = stop.StopOnFull(api.StatusB, "CARD", 100)
	require.ErrorContains(t, err, "unconfirmed")
	assert.True(t, hold)
	assert.Len(t, bus.writes, 1)
}

func TestEfacecQC45StopOnFullConfig(t *testing.T) {
	for _, cfg := range []map[string]any{
		{"mode": "type2", "stoponfull": []string{"CARD"}},
		{"mode": "dc", "stoponfull": []string{"*"}},
	} {
		_, err := NewEfacecQC45FromConfig(t.Context(), cfg)
		require.ErrorContains(t, err, "stoponfull")
	}
}
