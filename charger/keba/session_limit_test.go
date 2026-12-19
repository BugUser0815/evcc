package keba

import (
	"net"
	"testing"
	"time"

	"github.com/evcc-io/evcc/util"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionLimitUDP(t *testing.T) {
	socket := func() *net.UDPConn {
		conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		require.NoError(t, err)
		t.Cleanup(func() { conn.Close() })
		require.NoError(t, conn.SetDeadline(time.Now().Add(3*time.Second)))
		return conn
	}
	server := socket()
	listener := &Listener{
		log:     util.NewLogger("keba-test"),
		conn:    socket(),
		clients: make(map[string]chan<- UDPMsg),
		cache:   make(map[string]string),
	}
	client := &SessionClient{listener: listener, addr: server.LocalAddr().(*net.UDPAddr)}
	read := func() string {
		buf := make([]byte, 128)
		n, _, err := server.ReadFromUDP(buf)
		require.NoError(t, err)
		return string(buf[:n])
	}

	type response struct {
		report Report100
		err    error
	}
	done := make(chan response, 1)
	go func() {
		r, err := client.Session()
		done <- response{r, err}
	}()
	require.Equal(t, "report 100", read())
	addr := server.LocalAddr().String()
	listener.send(UDPMsg{Addr: addr, Message: []byte(OK)})
	listener.send(UDPMsg{Addr: "192.0.2.1:7090", Report: &Report{ID: 100}})
	listener.send(UDPMsg{Addr: addr, Report: &Report{ID: 2}})
	listener.send(UDPMsg{
		Addr:    addr,
		Report:  &Report{ID: 100},
		Message: []byte(`{"ID":"100","Serial":"00012345","Session ID":123,"Sec":14409,"started[s]":9,"ended[s]":0,"reason":0,"RFID tag":"0011223300000000"}`),
	})
	result := <-done
	require.NoError(t, result.err)
	assert.Equal(t, int64(123), result.report.SessionID)
	assert.Empty(t, listener.clients)
	require.Error(t, client.Stop("00112233"))
	require.NoError(t, client.Stop(result.report.RFIDTag))
	assert.Equal(t, "stop 0011223300000000", read())
}

func TestSessionLimitIncompleteReport(t *testing.T) {
	for _, report := range []string{
		`{}`,
		`{"started[s]":2,"reason":0}`,
		`{"started[s]":2,"ended[s]":0,"reason":null}`,
		`{"started[s]":2,"ended[s]":0,"reason":"unknown"}`,
	} {
		_, err := parseSession([]byte(report))
		require.Error(t, err)
	}
}

func TestSessionLimitDoesNotReplaceUDPSubscriber(t *testing.T) {
	addr := &net.UDPAddr{IP: net.IPv4(192, 0, 2, 1), Port: Port}
	ch := make(chan UDPMsg)
	l := &Listener{clients: map[string]chan<- UDPMsg{addr.String(): ch}}
	_, err := (&SessionClient{listener: l, addr: addr}).Session()
	require.ErrorContains(t, err, "already in use")
	assert.True(t, l.clients[addr.String()] == ch)
}
