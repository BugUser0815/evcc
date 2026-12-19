package core

import (
	"errors"
	"testing"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/util"
	"github.com/stretchr/testify/assert"
)

type sessionLimitCharger struct {
	api.Charger
	hold     bool
	status   api.ChargeStatus
	err      error
	commands []bool
	external bool
}

func (c *sessionLimitCharger) Enabled() (bool, error) {
	return c.external, nil
}

func (c *sessionLimitCharger) Enable(enabled bool) error {
	c.commands = append(c.commands, enabled)
	return nil
}

func (c *sessionLimitCharger) EnforceSessionLimit(status api.ChargeStatus) (bool, error) {
	c.status = status
	return c.hold, c.err
}

func TestLoadpointSessionLimit(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		lp := NewLoadpoint(util.NewLogger("lp"), nil)
		c := new(sessionLimitCharger)
		lp.charger, lp.status, lp.enabled = c, api.StatusC, enabled
		lp.wakeUpTimer = NewTimer()
		assert.False(t, lp.enforceSessionLimit())
		assert.Equal(t, api.StatusC, c.status)
		assert.Empty(t, c.commands)

		c.hold, c.err = true, errors.New("unconfirmed")
		assert.True(t, lp.enforceSessionLimit())
		assert.False(t, lp.enabled)
		lp.status = api.StatusB
		assert.True(t, lp.enforceSessionLimit())
		assert.Equal(t, []bool{false}, c.commands)
		c.external = true
		assert.True(t, lp.enforceSessionLimit())
		assert.Equal(t, []bool{false, false}, c.commands)

		lp.status, c.hold, c.err = api.StatusA, false, nil
		assert.False(t, lp.enforceSessionLimit())
		assert.Equal(t, api.StatusA, c.status)
	}
}
