package charger

import (
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/charger/keba"
	"github.com/evcc-io/evcc/util"
)

type kebaSessionClient interface {
	Session() (keba.Report100, error)
	Stop(string) error
}

type kebaStopOnFull struct {
	log    *util.Logger
	client kebaSessionClient
	serial uint32
	tags   []string

	armed     keba.Report100
	attempts  int
	nextCheck time.Time
	pollUntil time.Time
	confirmed bool
}

func (wb *Keba) newStopOnFull(uri string, tags []string) (*kebaStopOnFull, error) {
	for _, tag := range tags {
		if !keba.ValidTag(tag) {
			return nil, errors.New("stoponfull requires complete 16-digit hexadecimal KEBA RFID tags from report 100")
		}
	}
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
	return &kebaStopOnFull{log: wb.log, client: client, serial: binary.BigEndian.Uint32(b), tags: tags}, nil
}

func (s *kebaStopOnFull) reset() {
	s.armed = keba.Report100{}
	s.attempts = 0
	s.nextCheck = time.Time{}
	s.pollUntil = time.Time{}
	s.confirmed = false
}

func (s *kebaStopOnFull) PollForFullCharge(id string) bool {
	return !s.confirmed && s.attempts < 3 && s.armed.SessionID > 0 &&
		strings.EqualFold(id, s.armed.RFIDTag[:8]) && time.Now().Before(s.pollUntil)
}

func (s *kebaStopOnFull) StopOnFull(status api.ChargeStatus, id string, soc float64) (bool, error) {
	if status == api.StatusA {
		s.reset()
		return false, nil
	}

	// Register 1500 only exposes the first four bytes. Always recheck the full
	// tag and session number over UDP before requesting deauthorization.
	if id != "" && s.armed.SessionID != 0 && !strings.EqualFold(id, s.armed.RFIDTag[:8]) {
		s.reset()
	}
	if s.confirmed {
		if status == api.StatusB {
			return true, nil
		}
		s.reset()
	}
	eligible := len(id) == 8 && slices.ContainsFunc(s.tags, func(tag string) bool {
		return strings.EqualFold(tag[:8], id)
	})
	if !eligible && s.attempts == 0 {
		s.reset()
		return false, nil
	}

	if status == api.StatusC && soc >= 90 && soc <= 100 {
		s.pollUntil = time.Now().Add(15 * time.Minute)
	}
	arm := s.armed.SessionID == 0 && status == api.StatusC && soc > 0 && soc < 100
	full := s.armed.SessionID != 0 && soc == 100
	if !arm && !full && s.attempts == 0 {
		return false, nil
	}
	if time.Now().Before(s.nextCheck) {
		return s.attempts > 0 && status == api.StatusB, nil
	}

	r, err := s.client.Session()
	if err != nil {
		s.nextCheck = time.Now().Add(30 * time.Second)
		return s.attempts > 0 && status == api.StatusB, err
	}
	serial, err := strconv.ParseUint(r.Serial, 10, 32)
	if err != nil || uint32(serial) != s.serial || r.ID != 100 {
		s.reset()
		return false, errors.New("KEBA session report does not match the Modbus station")
	}
	if r.SessionID <= 0 || (s.armed.SessionID != 0 && (r.SessionID != s.armed.SessionID || r.StartedS != s.armed.StartedS)) {
		s.reset()
		return false, nil
	}
	if r.EndedS != 0 || r.Reason != 0 {
		if s.attempts > 0 {
			s.log.INFO.Println("KEBA session ended locally")
			s.confirmed = true
			return status == api.StatusB, nil
		}
		s.reset()
		return false, nil
	}
	if !eligible || !keba.ValidTag(r.RFIDTag) || !strings.EqualFold(r.RFIDTag[:8], id) ||
		!slices.ContainsFunc(s.tags, func(tag string) bool { return strings.EqualFold(tag, r.RFIDTag) }) {
		s.reset()
		return false, nil
	}
	if s.armed.SessionID == 0 {
		s.armed = r
		return false, nil
	}
	if !strings.EqualFold(s.armed.RFIDTag, r.RFIDTag) || r.EPres < s.armed.EPres {
		s.reset()
		return false, nil
	}

	if s.attempts >= 3 {
		s.nextCheck = time.Now().Add(time.Minute)
		return status == api.StatusB, errors.New("KEBA session stop unconfirmed, check the charging provider")
	}
	if soc != 100 || r.EPres <= 0 {
		if s.attempts > 0 {
			s.nextCheck = time.Now().Add(30 * time.Second)
		}
		return s.attempts > 0 && status == api.StatusB, nil
	}

	s.attempts++
	s.nextCheck = time.Now().Add(5 * time.Second)
	s.log.INFO.Printf("100%% SoC: requesting KEBA RFID session stop (attempt %d)", s.attempts)
	if err := s.client.Stop(r.RFIDTag); err != nil {
		return false, fmt.Errorf("request KEBA session stop: %w", err)
	}
	// Keep load management active until the station stops delivering energy.
	return status == api.StatusB, nil
}
