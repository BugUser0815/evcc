package charger

import (
	"errors"
	"testing"
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/charger/keba"
	"github.com/evcc-io/evcc/util"
	"github.com/evcc-io/evcc/util/templates"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type testKebaSessions struct {
	report  keba.Report100
	readErr error
	stopErr error
	reads   int
	stops   []string
}

func (c *testKebaSessions) Session() (keba.Report100, error) {
	c.reads++
	return c.report, c.readErr
}

func (c *testKebaSessions) Stop(tag string) error {
	c.stops = append(c.stops, tag)
	return c.stopErr
}

func newKebaLimitTest() (*kebaSessionLimit, *testKebaSessions) {
	client := &testKebaSessions{report: keba.Report100{
		ID:        100,
		Serial:    "00012345",
		SessionID: 17,
		StartedS:  60,
		Sec:       14460,
		RFIDTag:   "00aabbcc11223300",
	}}
	return &kebaSessionLimit{log: util.NewLogger("keba"), client: client, serial: 12345}, client
}

func TestKebaSessionLimitClock(t *testing.T) {
	for _, tc := range []struct {
		seconds int64
		status  api.ChargeStatus
		want    bool
	}{
		{0, api.StatusC, false},
		{14399, api.StatusB, false},
		{14399, api.StatusC, false},
		{14400, api.StatusB, true},
		{14400, api.StatusC, true},
		{17500, api.StatusC, true},
		{17500, api.StatusA, false},
	} {
		// First observation after an evcc restart, no SoC or energy reading.
		s, client := newKebaLimitTest()
		client.report.Sec = client.report.StartedS + tc.seconds
		hold, err := s.EnforceSessionLimit(tc.status)
		require.NoError(t, err)
		assert.Equal(t, tc.want, hold)
		if tc.want {
			assert.Equal(t, []string{client.report.RFIDTag}, client.stops)
		} else {
			assert.Empty(t, client.stops)
		}
	}
}

func TestKebaSessionLimitSynchronizedStation(t *testing.T) {
	const start int64 = 1767225600
	for _, tc := range []struct {
		uptime int64
		age    int64
		hold   bool
		bad    bool
	}{
		{356, 129, false, false},
		{18000, 14399, false, false},
		{18000, 14400, true, false},
		{start + 14400, 14400, true, false},
		{100, 14400, false, true},
		{18000, -60, false, true},
	} {
		s, c := newKebaLimitTest()
		c.report.StartedS, c.report.Sec = start, tc.uptime
		hold, err := s.check(api.StatusB, time.Unix(start+tc.age, 0))
		assert.Equal(t, tc.bad, err != nil)
		assert.Equal(t, tc.hold, hold)
		assert.Equal(t, tc.hold, len(c.stops) == 1)
	}
}

func TestKebaSessionLimitPauseAndNextGuest(t *testing.T) {
	s, c := newKebaLimitTest()
	now := time.Now()
	check := func(status api.ChargeStatus, want bool) {
		t.Helper()
		hold, err := s.check(status, now)
		require.NoError(t, err)
		assert.Equal(t, want, hold)
		now = now.Add(5 * time.Second)
	}
	c.report.Sec -= 5
	check(api.StatusC, false)
	c.report.Sec += 5
	check(api.StatusB, true)
	c.report.EndedS = c.report.Sec
	c.report.Reason = 10
	check(api.StatusB, true)
	check(api.StatusB, true)
	require.Len(t, c.stops, 1)
	c.report.SessionID++
	c.report.StartedS = c.report.Sec
	c.report.Reason, c.report.EndedS = 0, 0
	check(api.StatusC, false)
	c.report.Sec += 14400
	c.report.RFIDTag = "5566778800000000"
	check(api.StatusC, true)
	require.Equal(t, []string{"00aabbcc11223300", "5566778800000000"}, c.stops)
	check(api.StatusA, false)
}

func TestKebaSessionLimitInvalidOrClosed(t *testing.T) {
	for _, tc := range []struct {
		change func(*keba.Report100)
		bad    bool
	}{
		{func(r *keba.Report100) { r.Serial = "12346" }, true},
		{func(r *keba.Report100) { r.ID++ }, true},
		{func(r *keba.Report100) { r.StartedS = -1 }, true},
		{func(r *keba.Report100) { r.Sec = r.StartedS - 1 }, true},
		{func(r *keba.Report100) { r.SessionID = 0 }, false},
		{func(r *keba.Report100) { r.EndedS = r.Sec }, false},
		{func(r *keba.Report100) { r.Reason = 1 }, false},
	} {
		s, c := newKebaLimitTest()
		tc.change(&c.report)
		hold, err := s.EnforceSessionLimit(api.StatusB)
		assert.Equal(t, tc.bad, err != nil)
		assert.False(t, hold)
		assert.Empty(t, c.stops)
	}
}

func TestKebaSessionLimitWithoutUsableTag(t *testing.T) {
	for _, tag := range []string{"", "0000000000000000", "01234567", "0123456789abcde!"} {
		s, c := newKebaLimitTest()
		c.report.RFIDTag = tag
		hold, err := s.EnforceSessionLimit(api.StatusC)
		assert.ErrorContains(t, err, "suspending power only")
		assert.True(t, hold)
		assert.Empty(t, c.stops)
	}
}

func TestKebaSessionLimitRetries(t *testing.T) {
	s, c := newKebaLimitTest()
	now := time.Now()
	c.stopErr = errors.New("write")
	hold, err := s.check(api.StatusC, now)
	require.ErrorIs(t, err, c.stopErr)
	assert.True(t, hold)
	c.stopErr = nil
	hold, err = s.check(api.StatusB, now.Add(time.Second))
	require.NoError(t, err)
	assert.True(t, hold)
	assert.Equal(t, 1, c.reads)
	c.readErr = errors.New("timeout")
	hold, err = s.check(api.StatusB, now.Add(5*time.Second))
	require.ErrorIs(t, err, c.readErr)
	assert.True(t, hold)
	require.Len(t, c.stops, 1)
	c.readErr = nil
	for i := 2; i < 5; i++ {
		hold, err = s.check(api.StatusB, now.Add(time.Duration(i)*5*time.Second))
		assert.True(t, hold)
	}
	assert.ErrorContains(t, err, "unconfirmed")
	assert.Len(t, c.stops, 3)
}

func TestKebaSessionLimitTemplate(t *testing.T) {
	cfg := map[string]any{
		"template": "keba-modbus",
		"modbus":   "tcpip",
		"host":     "192.0.2.1",
		"port":     502,
	}
	inst, err := templates.RenderInstance(templates.Charger, cfg)
	require.NoError(t, err)
	assert.NotContains(t, inst.Other, "stopafter4h")
	cfg["stopafter4h"] = true
	inst, err = templates.RenderInstance(templates.Charger, cfg)
	require.NoError(t, err)
	var cc struct {
		StopAfter4h bool
		Other       map[string]any `mapstructure:",remain"`
	}
	require.NoError(t, util.DecodeOther(inst.Other, &cc))
	assert.True(t, cc.StopAfter4h)
}
