package keba

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/evcc-io/evcc/util"
)

// SessionClient uses the existing KEBA listener for one directly addressed P30.
type SessionClient struct {
	listener *Listener
	addr     *net.UDPAddr
}

// NewSessionClient prepares unicast session commands for the Modbus host.
func NewSessionClient(log *util.Logger, uri string) (*SessionClient, error) {
	host, _, err := net.SplitHostPort(uri)
	if err != nil {
		return nil, fmt.Errorf("KEBA Modbus address: %w", err)
	}
	addr, err := net.ResolveUDPAddr("udp4", net.JoinHostPort(host, fmt.Sprint(Port)))
	if err != nil {
		return nil, fmt.Errorf("KEBA UDP address: %w", err)
	}
	if !addr.IP.IsGlobalUnicast() {
		return nil, errors.New("KEBA UDP requires a unicast address")
	}
	listener, err := Instance(log)
	if err != nil {
		return nil, fmt.Errorf("KEBA UDP listener: %w", err)
	}
	return &SessionClient{listener: listener, addr: addr}, nil
}

// Session reads report 100. Replies always arrive on UDP port 7090.
func (c *SessionClient) Session() (Report100, error) {
	l := c.listener
	addr := c.addr.String()
	ch := make(chan UDPMsg, 4)
	l.mux.Lock()
	if _, ok := l.clients[addr]; ok {
		l.mux.Unlock()
		return Report100{}, errors.New("KEBA UDP address already in use")
	}
	l.clients[addr] = ch
	l.mux.Unlock()
	defer func() {
		l.mux.Lock()
		if l.clients[addr] == ch {
			delete(l.clients, addr)
		}
		l.mux.Unlock()
	}()

	if _, err := l.conn.WriteToUDP([]byte("report 100"), c.addr); err != nil {
		return Report100{}, fmt.Errorf("request KEBA session: %w", err)
	}
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	for {
		select {
		case msg := <-ch:
			if msg.Addr != addr || msg.Report == nil || msg.Report.ID != 100 {
				continue
			}
			return parseSession(msg.Message)
		case <-timer.C:
			return Report100{}, errors.New("KEBA report 100 timeout, check UDP 7090")
		}
	}
}

func parseSession(data []byte) (Report100, error) {
	var r Report100
	if err := json.Unmarshal(data, &r); err != nil {
		return Report100{}, errors.New("invalid KEBA session report")
	}
	// Missing end markers must not be interpreted as an active transaction.
	var markers struct {
		Sec     *int64 `json:"Sec"`
		Session *int64 `json:"Session ID"`
		Started *int64 `json:"started[s]"`
		Ended   *int64 `json:"ended[s]"`
		Reason  *int   `json:"reason"`
	}
	if err := json.Unmarshal(data, &markers); err != nil || markers.Sec == nil || markers.Session == nil ||
		markers.Started == nil || markers.Ended == nil || markers.Reason == nil {
		return Report100{}, errors.New("incomplete KEBA session report")
	}
	return r, nil
}

// ValidTag checks the eight-byte RFID token required by the KEBA stop command.
func ValidTag(tag string) bool {
	if len(tag) != 16 || tag == "0000000000000000" {
		return false
	}
	_, err := hex.DecodeString(tag)
	return err == nil
}

// Stop requests deauthorization. Only the next session report confirms its effect.
func (c *SessionClient) Stop(tag string) error {
	if !ValidTag(tag) {
		return errors.New("invalid KEBA session tag")
	}
	// P30 requires at least 100 ms between different UDP commands.
	time.Sleep(100 * time.Millisecond)
	_, err := c.listener.conn.WriteToUDP([]byte("stop "+tag), c.addr)
	return err
}
