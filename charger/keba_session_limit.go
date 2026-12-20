package charger

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/charger/keba"
	"github.com/evcc-io/evcc/util"
)

type kebaSessionClient interface {
	Session() (keba.Report100, error)
	Stop(string) error
}

type kebaSessionLimit struct {
	log    *util.Logger
	client kebaSessionClient
	serial uint32

	nextCheck time.Time
	expiredID int64
	started   int64
	attempts  int
	confirmed bool
}

func (wb *Keba) newSessionLimiter(uri string) (*kebaSessionLimit, error) {
	b, err := wb.conn.ReadHoldingRegisters(kebaRegSerial, 2)
	if err != nil {
		return nil, fmt.Errorf("read KEBA serial: %w", err)
	}
	if len(b) != 4 || binary.BigEndian.Uint32(b) == 0 {
		return nil, errors.New("invalid KEBA serial")
	}
	client, err := keba.NewSessionClient(wb.log, uri)
	if err != nil {
		return nil, err
	}
	return &kebaSessionLimit{log: wb.log, client: client, serial: binary.BigEndian.Uint32(b)}, nil
}

func (s *kebaSessionLimit) reset() {
	s.expiredID, s.started, s.attempts = 0, 0, 0
	s.confirmed = false
}

func (s *kebaSessionLimit) EnforceSessionLimit(status api.ChargeStatus) (bool, error) {
	return s.check(status, time.Now())
}

// On a synchronized P30, started[s] can be a UTC Unix timestamp while
// Sec is still device uptime. Never subtract values from different clocks.
func kebaElapsed(r keba.Report100, now time.Time) (int64, error) {
	const unix2000 = 946684800
	elapsed := r.Sec - r.StartedS
	if r.StartedS >= unix2000 && r.Sec < unix2000 {
		elapsed = now.Unix() - r.StartedS
	}
	if r.Sec < 0 || r.StartedS < 0 || elapsed < 0 || elapsed > r.Sec ||
		(r.Sec >= unix2000 && r.StartedS < unix2000) {
		return 0, errors.New("inconsistent KEBA session clock, check time synchronization")
	}
	return elapsed, nil
}

func (s *kebaSessionLimit) check(status api.ChargeStatus, now time.Time) (bool, error) {
	if status == api.StatusA {
		s.reset()
		return false, nil
	}
	// The P30 requires at least five seconds between identical UDP commands.
	if now.Before(s.nextCheck) {
		return s.expiredID != 0, nil
	}
	s.nextCheck = now.Add(5 * time.Second)

	r, err := s.client.Session()
	if err != nil {
		return s.expiredID != 0, err
	}
	serial, err := strconv.ParseUint(r.Serial, 10, 32)
	if err != nil || uint32(serial) != s.serial || r.ID != 100 {
		return s.expiredID != 0, errors.New("KEBA session report does not match the Modbus station")
	}
	if r.SessionID < 0 {
		return s.expiredID != 0, errors.New("invalid KEBA session number")
	}
	if r.SessionID != s.expiredID || r.StartedS != s.started {
		s.reset()
	}
	if r.SessionID == 0 {
		return false, nil
	}
	if r.EndedS != 0 || r.Reason != 0 {
		// Report 100 retains the last closed session until the next start.
		if s.expiredID != 0 && !s.confirmed {
			s.confirmed = true
			s.log.INFO.Println("KEBA session ended locally")
		}
		return s.expiredID != 0, nil
	}

	// Only act on a fresh report for this station, never a cached RFID tag.
	elapsed, err := kebaElapsed(r, now)
	if err != nil {
		return s.expiredID != 0, err
	}
	if elapsed < 4*60*60 && s.expiredID == 0 {
		return false, nil
	}
	if s.confirmed {
		return true, nil
	}
	s.expiredID, s.started = r.SessionID, r.StartedS
	if !keba.ValidTag(r.RFIDTag) {
		return true, errors.New("KEBA session expired without a usable RFID tag, suspending power only, check billing")
	}
	if s.attempts >= 3 {
		return true, errors.New("KEBA session stop unconfirmed, check the charging provider")
	}

	s.attempts++
	s.log.INFO.Printf("four hours elapsed, requesting KEBA session stop (attempt %d)", s.attempts)
	if err := s.client.Stop(r.RFIDTag); err != nil {
		return true, fmt.Errorf("request KEBA session stop: %w", err)
	}
	return true, nil
}
