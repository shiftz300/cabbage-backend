package mcd

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/shiftz300/cabbage-backend/internal/replay"
	"github.com/shiftz300/cabbage-backend/internal/store"
)

type Config struct {
	Local             string    `json:"local"`
	Remote            string    `json:"remote"`
	IntervalMS        int       `json:"interval_ms"`
	PublishIntervalMS int       `json:"publish_interval_ms,omitempty"`
	TimeoutMS         int       `json:"timeout_ms"`
	ByteOrder         string    `json:"byte_order"`
	TX                mcdLayout `json:"tx"`
	RX                mcdLayout `json:"rx"`
	RXManifest        string    `json:"rx_manifest,omitempty"`
}

func LoadConfig(path string) (Config, error) {
	var c Config
	f, err := os.Open(path)
	if err != nil {
		return c, err
	}
	defer f.Close()
	if err := store.DecodeJSON(f, &c); err != nil {
		return c, err
	}
	if c.RXManifest != "" {
		if c.RX.Bytes != 0 || len(c.RX.Fields) != 0 {
			return c, fmt.Errorf("specify rx or rx_manifest")
		}
		path := c.RXManifest
		if !filepath.IsAbs(path) {
			path = filepath.Join(filepath.Dir(f.Name()), path)
		}
		layout, order, err := loadMCDManifest(path)
		if err != nil {
			return c, fmt.Errorf("MCD manifest: %w", err)
		}
		if c.ByteOrder != "" && c.ByteOrder != order {
			return c, fmt.Errorf("MCD manifest byte order conflicts with config")
		}
		c.ByteOrder, c.RX = order, layout
	}
	return c, nil
}

type State struct {
	Enabled       bool            `json:"enabled"`
	ReceiveOnly   bool            `json:"receive_only"`
	Connected     bool            `json:"connected"`
	Local         string          `json:"local,omitempty"`
	Target        string          `json:"target,omitempty"`
	Remote        string          `json:"remote,omitempty"`
	RXPeer        string          `json:"rx_peer,omitempty"`
	LastPeer      string          `json:"last_peer,omitempty"`
	LastBytes     int             `json:"last_bytes"`
	RejectReason  string          `json:"reject_reason,omitempty"`
	TXPackets     uint64          `json:"tx_packets"`
	RXPackets     uint64          `json:"rx_packets"`
	Rejected      uint64          `json:"rejected_packets"`
	LastRX        string          `json:"last_rx,omitempty"`
	TXHex         string          `json:"tx_hex,omitempty"`
	RXHex         string          `json:"rx_hex,omitempty"`
	TXError       string          `json:"tx_error,omitempty"`
	RXError       string          `json:"rx_error,omitempty"`
	Feedback      map[string]any  `json:"feedback"`
	MotorCommands map[string]bool `json:"motor_commands,omitempty"`
}

type mcdTargetChange struct {
	address *net.UDPAddr
	label   string
	reply   chan State
}

type Adapter struct {
	config        Config
	conn          *net.UDPConn
	remote        *net.UDPAddr
	order         binary.ByteOrder
	player        *replay.Player
	recorder      *RecordingManager
	targetChanges chan mcdTargetChange
	motorChanges  chan motorChange

	mu      sync.RWMutex
	current State
	cancel  context.CancelFunc
	done    chan struct{}
}

func Start(ctx context.Context, c Config, p *replay.Player, recorder *RecordingManager) (*Adapter, error) {
	if c.IntervalMS < 1 || c.IntervalMS > 1000 || c.TimeoutMS < c.IntervalMS || c.TimeoutMS > 60000 {
		return nil, fmt.Errorf("invalid MCD interval_ms or timeout_ms")
	}
	var order binary.ByteOrder
	switch c.ByteOrder {
	case "little":
		order = binary.LittleEndian
	case "big":
		order = binary.BigEndian
	default:
		return nil, fmt.Errorf("invalid MCD byte_order")
	}
	if c.PublishIntervalMS < 0 || c.PublishIntervalMS > 1000 {
		return nil, fmt.Errorf("invalid MCD publish_interval_ms")
	}
	receiveOnly := c.TX.Bytes == 0 && len(c.TX.Fields) == 0
	if !receiveOnly {
		if err := c.TX.validate(); err != nil {
			return nil, fmt.Errorf("MCD tx layout: %w", err)
		}
	}
	if err := c.RX.validate(); err != nil {
		return nil, fmt.Errorf("MCD rx layout: %w", err)
	}
	for _, f := range c.TX.Fields {
		if motorID(f.Signal) != "" {
			if f.Type != "BOOL" {
				return nil, fmt.Errorf("manual motor command %s must be BOOL", f.Signal)
			}
			continue
		}
		if f.Signal == "playing" {
			if f.Type != "BOOL" {
				return nil, fmt.Errorf("playing must be BOOL")
			}
			continue
		}
		if !p.HasSignal(f.Signal) {
			return nil, fmt.Errorf("MCD tx: signal %q missing from dictionary", f.Signal)
		}
	}
	local, err := net.ResolveUDPAddr("udp4", c.Local)
	if err != nil {
		return nil, fmt.Errorf("MCD local: %w", err)
	}
	remote, remoteLabel, err := ResolveTarget(c.Remote)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP("udp4", local)
	if err != nil {
		return nil, fmt.Errorf("MCD listen: %w", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	a := &Adapter{
		config: c, conn: conn, remote: remote, order: order, player: p, recorder: recorder, targetChanges: make(chan mcdTargetChange), motorChanges: make(chan motorChange),
		current: State{Enabled: true, ReceiveOnly: receiveOnly, Local: conn.LocalAddr().String(), Target: remoteLabel, Remote: remoteLabel, Feedback: c.RX.unknown(), MotorCommands: c.TX.stoppedMotors()},
		cancel:  cancel, done: make(chan struct{}),
	}
	go a.loop(ctx)
	return a, nil
}

func ResolveTarget(value string) (*net.UDPAddr, string, error) {
	value = strings.TrimSpace(value)
	remoteAddress := value
	autoPeer := strings.HasPrefix(remoteAddress, "auto:")
	if autoPeer {
		remoteAddress = strings.TrimPrefix(remoteAddress, "auto")
	}
	remote, err := net.ResolveUDPAddr("udp4", remoteAddress)
	if err != nil {
		return nil, "", fmt.Errorf("MCD target: %w", err)
	}
	if remote.Port == 0 || (!autoPeer && (remote.IP.IsUnspecified() || remote.IP.IsMulticast() || remote.IP.Equal(net.IPv4bcast) || len(remote.IP) == 0)) {
		return nil, "", fmt.Errorf("MCD target must be a unicast IPv4 address with a nonzero port, or auto:port")
	}
	label := remote.String()
	if autoPeer {
		label = "auto:" + fmt.Sprint(remote.Port)
	}
	return remote, label, nil
}

// Change the peer at runtime on the receiver goroutine. The UDP socket retains
// its local port so NX can continue sending even when the target is edited.
func (a *Adapter) SetTarget(ctx context.Context, address *net.UDPAddr, label string) (State, error) {
	change := mcdTargetChange{address: address, label: label, reply: make(chan State, 1)}
	select {
	case a.targetChanges <- change:
	case <-ctx.Done():
		return State{}, ctx.Err()
	case <-a.done:
		return State{}, fmt.Errorf("MCD adapter stopped")
	}
	select {
	case state := <-change.reply:
		return state, nil
	case <-a.done:
		return State{}, fmt.Errorf("MCD adapter stopped")
	}
}

func (l mcdLayout) unknown() map[string]any {
	values := make(map[string]any, len(l.Fields))
	for _, f := range l.Fields {
		values[f.Signal] = nil
	}
	return values
}

func (a *Adapter) State() State {
	if a == nil {
		return State{Feedback: map[string]any{}}
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.current
}

// Feedback maps are immutable once published. Diagnostics remain available
// through HTTP even when the peer is silent or sends malformed packets.
func (a *Adapter) update(s State, publish bool) {
	a.mu.Lock()
	a.current = s
	a.mu.Unlock()
	if publish {
		a.player.Publish(replay.Message{Type: "mcd", Data: s})
	}
}

func (a *Adapter) Close() {
	a.cancel()
	<-a.done
}

func (a *Adapter) loop(ctx context.Context) {
	defer close(a.done)
	defer a.conn.Close()
	c := a.config
	interval := time.Duration(c.IntervalMS) * time.Millisecond
	timeout := time.Duration(c.TimeoutMS) * time.Millisecond
	tx := make([]byte, c.TX.Bytes)
	rx := make([]byte, 65536)
	s := a.State()
	var lastRX, lastPublish time.Time
	nextSend := time.Now()
	remote := a.remote
	var receivePeer *net.UDPAddr
	if len(remote.IP) != 0 {
		receivePeer = remote
	}

	// Send a final zero image on orderly shutdown, using a bounded write.
	defer func() {
		if len(tx) == 0 || len(remote.IP) == 0 {
			return
		}
		clear(tx)
		a.conn.SetWriteDeadline(time.Now().Add(interval))
		a.conn.WriteToUDP(tx, remote)
	}()

	publish := true
	for ctx.Err() == nil {
		now := time.Now()
		select {
		case change := <-a.targetChanges:
			// Stop any former simulated command before switching a TX peer.
			if len(tx) != 0 && len(remote.IP) != 0 {
				clear(tx)
				a.conn.SetWriteDeadline(now.Add(interval))
				a.conn.WriteToUDP(tx, remote)
			}
			remote = change.address
			receivePeer = nil
			if len(remote.IP) != 0 {
				receivePeer = remote
			}
			lastRX = time.Time{}
			nextSend = now
			s = State{Enabled: true, ReceiveOnly: s.ReceiveOnly, Local: s.Local,
				Target: change.label, Remote: change.label, Feedback: c.RX.unknown(), MotorCommands: c.TX.stoppedMotors()}
			a.update(s, true)
			lastPublish = now
			publish = false
			change.reply <- s
		default:
		}
		if s.Connected && now.Sub(lastRX) >= timeout {
			s.Connected = false
			s.Feedback = c.RX.unknown()
			s.RXError = "receive timeout"
			s.MotorCommands = c.TX.stoppedMotors()
			nextSend = now
			publish = true
		}
		select {
		case change := <-a.motorChanges:
			err := s.setMotor(change.id, change.enabled)
			if err == nil {
				// Send the new image on this iteration, independent of replay state.
				nextSend = now
				a.update(s, true)
				lastPublish = now
			}
			change.reply <- motorResult{state: s, err: err}
		default:
		}
		if !now.Before(nextSend) {
			oldHex, oldError := s.TXHex, s.TXError
			s.TXError = ""
			if err := c.TX.encode(tx, a.order, a.player.State(), s.MotorCommands); err != nil {
				s.TXError = err.Error()
			}
			if len(tx) != 0 && len(remote.IP) != 0 {
				a.conn.SetWriteDeadline(now.Add(interval))
				if _, err := a.conn.WriteToUDP(tx, remote); err != nil {
					s.TXError = err.Error()
				} else {
					s.TXPackets++
					s.TXHex = hex.EncodeToString(tx)
				}
			}
			publish = publish || oldHex != s.TXHex || oldError != s.TXError
			nextSend = now.Add(interval)
		}

		// Publish changes promptly and a diagnostic heartbeat once per second.
		if (publish && now.Sub(lastPublish) >= time.Duration(c.PublishIntervalMS)*time.Millisecond) || now.Sub(lastPublish) >= time.Second {
			a.update(s, true)
			lastPublish = now
			publish = false
		} else {
			a.update(s, false)
		}

		deadline := nextSend
		if s.Connected && lastRX.Add(timeout).Before(deadline) {
			deadline = lastRX.Add(timeout)
		}
		a.conn.SetReadDeadline(deadline)
		n, peer, err := a.conn.ReadFromUDP(rx)
		if err != nil {
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
				continue
			}
			s.RXError = err.Error()
			a.update(s, true)
			// An unexpected socket error must not create a busy loop.
			select {
			case <-ctx.Done():
			case <-time.After(interval):
			}
			continue
		}
		s.LastPeer = peer.String()
		s.LastBytes = n
		if receivePeer != nil && (peer.Port != receivePeer.Port || !peer.IP.Equal(receivePeer.IP)) {
			s.Rejected++
			s.RejectReason = "unexpected sender"
			continue
		}

		s.RXHex = hex.EncodeToString(rx[:n])
		values, err := c.RX.decode(rx[:n], a.order)
		if err != nil {
			s.Rejected++
			publish = publish || s.RXError != err.Error()
			s.RXError = err.Error()
			s.RejectReason = err.Error()
			continue
		}
		// NX can transmit from a different source port than its receive port.
		// Learn the sending endpoint and use its IP with the configured
		// destination port for commands.
		if receivePeer == nil {
			receivePeer = peer
			remote = &net.UDPAddr{IP: peer.IP, Port: remote.Port}
			s.Remote = remote.String()
			nextSend = time.Now()
		}
		s.RXPeer = receivePeer.String()
		lastRX = time.Now()
		a.recorder.capture(rx[:n], lastRX)
		publish = publish || !s.Connected || s.RXError != "" || !maps.Equal(s.Feedback, values)
		s.Connected = true
		s.RXPackets++
		s.LastRX = lastRX.UTC().Format(time.RFC3339Nano)
		s.Feedback = values
		s.RXError = ""
	}
}
