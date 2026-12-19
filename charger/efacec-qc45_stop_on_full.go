package charger

import (
	"encoding/binary"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/util/modbus"
)

type qc45StopOnFull struct {
	charger *EfacecQC45
	tags    []string

	armed       qc45Session
	requestedAt time.Time
	warned      bool
}

type qc45Session struct {
	tag       string
	connector uint16
	seconds   uint16
	energy    uint32
	soc       uint16
}

// Read the card, connector, counters and SoC in one native bridge snapshot.
func (s *qc45StopOnFull) session() (qc45Session, error) {
	block := modbus.Block{Register: qc45RegSchema, Count: qc45RegDCIdentifier + qc45IdentifierRegisters - qc45RegSchema}
	c := s.charger
	c.ioMu.Lock()
	b, err := c.conn.ReadHoldingRegisters(block.Register, block.Count)
	c.ioMu.Unlock()
	if err != nil {
		return qc45Session{}, fmt.Errorf("read QC45 session: %w", err)
	}
	if len(b) != int(block.Count)*2 {
		return qc45Session{}, fmt.Errorf("unexpected QC45 session block length %d", len(b))
	}

	word := func(reg uint16) uint16 {
		return binary.BigEndian.Uint16(b[block.ByteOffset(reg):])
	}
	connector := word(qc45RegDCConnector)
	n := int(word(qc45RegDCIdentifier))
	if word(qc45RegSchema) != 1 || word(qc45RegSessionFlags)&qc45FlagDCSession == 0 ||
		(connector != 1 && connector != 2) || n == 0 || n > 32 {
		return qc45Session{}, nil
	}

	data := b[block.ByteOffset(qc45RegDCIdentifier+1):]
	return qc45Session{
		tag:       strings.TrimSpace(string(data[:n])),
		connector: connector,
		seconds:   word(135),
		energy:    binary.BigEndian.Uint32(b[block.ByteOffset(136):]),
		soc:       word(qc45RegDCSoc),
	}, nil
}

func (s *qc45StopOnFull) StopOnFull(status api.ChargeStatus, id string, soc float64) (bool, error) {
	if status == api.StatusA || (id != "" && id != s.armed.tag) {
		if status == api.StatusA && !s.requestedAt.IsZero() {
			s.charger.log.INFO.Println("QC45 DC session ended locally")
		}
		s.armed = qc45Session{}
		s.requestedAt = time.Time{}
		s.warned = false
	}
	if !s.requestedAt.IsZero() {
		if !s.warned && time.Since(s.requestedAt) >= 30*time.Second {
			s.warned = true
			return true, fmt.Errorf("QC45 DC session stop unconfirmed, check the station and charging provider")
		}
		return true, nil
	}
	if status == api.StatusA || id == "" || !slices.Contains(s.tags, id) {
		s.armed = qc45Session{}
		return false, nil
	}

	charging := status == api.StatusC && soc > 0 && soc < 100
	if !charging && (soc != 100 || s.armed.tag == "") {
		return false, nil
	}
	current, err := s.session()
	if err != nil {
		return false, err
	}
	if current.tag != id {
		s.armed = qc45Session{}
		return false, nil
	}

	if charging && current.soc > 0 && current.soc < 100 {
		s.armed = current
		return false, nil
	}
	if current.connector != s.armed.connector || current.seconds < s.armed.seconds || current.energy < s.armed.energy {
		s.armed = qc45Session{}
		return false, nil
	}
	if soc != 100 || current.soc != 100 {
		return false, nil
	}

	// Explicit zero invokes the station's DC RemoteStop guard. Even on a
	// failed write the heartbeat must keep revoking the permit.
	s.requestedAt = time.Now()
	s.charger.log.INFO.Println("100% SoC: requesting QC45 DC session stop")
	return true, s.charger.Enable(false)
}
