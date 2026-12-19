package charger

import (
	"errors"
	"testing"
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/charger/keba"
	"github.com/evcc-io/evcc/util"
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

func newKebaFullTest() (*kebaStopOnFull, *testKebaSessions) {
	client := &testKebaSessions{report: keba.Report100{
		ID:        100,
		Serial:    "00012345",
		SessionID: 17,
		StartedS:  60,
		EPres:     1500,
		RFIDTag:   "00aabbcc11223300",
	}}
	s := &kebaStopOnFull{
		log:    util.NewLogger("keba"),
		client: client,
		serial: 12345,
		tags:   []string{"00AABBCC11223300", "0011223300000000"},
	}
	return s, client
}

func TestKebaStopOnFull(t *testing.T) {
	s, client := newKebaFullTest()
	const id = "00aabbcc"
	for _, soc := range []float64{100, 0, 97, 99.9, 0} {
		hold, err := s.StopOnFull(api.StatusC, id, soc)
		require.NoError(t, err)
		assert.False(t, hold)
	}
	assert.Empty(t, client.stops)
	assert.Equal(t, 1, client.reads)
	hold, err := s.StopOnFull(api.StatusB, id, 100)
	require.NoError(t, err)
	assert.True(t, hold)
	assert.False(t, s.confirmed)
	assert.Equal(t, []string{client.report.RFIDTag}, client.stops)
	assert.Equal(t, 2, client.reads)

	s.nextCheck = time.Time{}
	client.report.EndedS = 600
	client.report.Reason = 10
	hold, err = s.StopOnFull(api.StatusB, "", 0)
	require.NoError(t, err)
	assert.True(t, hold)
	assert.True(t, s.confirmed)
	hold, err = s.StopOnFull(api.StatusB, id, 100)
	require.NoError(t, err)
	assert.True(t, hold)
	assert.Len(t, client.stops, 1)
	assert.Equal(t, 3, client.reads)
	hold, err = s.StopOnFull(api.StatusA, "", 0)
	require.NoError(t, err)
	assert.False(t, hold)
	assert.False(t, s.confirmed)
	assert.Zero(t, s.armed.SessionID)
}

func TestKebaStopOnFullPreservesOtherSessions(t *testing.T) {
	for _, tc := range []struct {
		name string
		id   string
		edit func(*keba.Report100)
	}{
		{"guest", "99887766", nil},
		{"no identifier", "", nil},
		{"other authorized card", "00112233", nil},
		{"same four bytes", "00aabbcc", func(r *keba.Report100) { r.RFIDTag = "00aabbcc44332211" }},
		{"missing tag", "00aabbcc", func(r *keba.Report100) { r.RFIDTag = "" }},
		{"same card new session", "00aabbcc", func(r *keba.Report100) { r.SessionID++ }},
		{"reboot", "00aabbcc", func(r *keba.Report100) { r.StartedS-- }},
		{"no session", "00aabbcc", func(r *keba.Report100) { r.SessionID = 0 }},
		{"ended", "00aabbcc", func(r *keba.Report100) { r.EndedS = 70 }},
		{"deauthorized", "00aabbcc", func(r *keba.Report100) { r.Reason = 10 }},
		{"counter reset", "00aabbcc", func(r *keba.Report100) { r.EPres = 1 }},
		{"energy missing", "00aabbcc", func(r *keba.Report100) { r.EPres = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, client := newKebaFullTest()
			_, err := s.StopOnFull(api.StatusC, "00aabbcc", 98)
			require.NoError(t, err)
			if tc.edit != nil {
				tc.edit(&client.report)
			}
			hold, err := s.StopOnFull(api.StatusC, tc.id, 100)
			require.NoError(t, err)
			assert.False(t, hold)
			assert.Empty(t, client.stops)
		})
	}
}

func TestKebaStopOnFullErrors(t *testing.T) {
	s, client := newKebaFullTest()
	const id = "00aabbcc"
	client.report.Serial = "12346"
	_, err := s.StopOnFull(api.StatusC, id, 90)
	require.Error(t, err)
	client.report.Serial = "12345"
	_, err = s.StopOnFull(api.StatusC, id, 99)
	require.NoError(t, err)
	client.readErr = errors.New("no UDP reply")
	hold, err := s.StopOnFull(api.StatusC, id, 100)
	require.ErrorIs(t, err, client.readErr)
	assert.False(t, hold)
	assert.Empty(t, client.stops)

	client.readErr = nil
	client.stopErr = errors.New("failed to send")
	for range 3 {
		s.nextCheck = time.Time{}
		hold, err = s.StopOnFull(api.StatusC, id, 100)
		require.ErrorIs(t, err, client.stopErr)
		assert.False(t, hold, "preserve load management while still charging")
	}
	s.nextCheck = time.Time{}
	_, err = s.StopOnFull(api.StatusC, id, 100)
	require.ErrorContains(t, err, "unconfirmed")
	assert.Len(t, client.stops, 3)
	assert.False(t, s.confirmed)
}

func TestKebaStopOnFullInvalidTag(t *testing.T) {
	for _, tag := range []string{"", "*", "0000000000000000", "00aabbcc", "1234567890abcdef\n", "xxxxxxxxxxxxxxxx"} {
		_, err := new(Keba).newStopOnFull("", []string{tag})
		require.ErrorContains(t, err, "stoponfull")
	}
}

func TestKebaStopOnFullLateReading(t *testing.T) {
	s, client := newKebaFullTest()
	const id = "00aabbcc"
	_, err := s.StopOnFull(api.StatusC, id, 80)
	require.NoError(t, err)
	assert.False(t, s.PollForFullCharge(id))
	_, err = s.StopOnFull(api.StatusC, id, 99)
	require.NoError(t, err)
	_, err = s.StopOnFull(api.StatusB, id, 0)
	require.NoError(t, err)
	assert.True(t, s.PollForFullCharge(id))
	assert.False(t, s.PollForFullCharge("aaaaaaaa"))
	assert.Empty(t, client.stops)
	s.pollUntil = time.Now().Add(-time.Second)
	assert.False(t, s.PollForFullCharge(id))
}
