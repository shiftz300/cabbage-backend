package replay

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"sync"
	"time"

	"github.com/shiftz300/cabbage-backend/internal/store"
)

type SignalMeta struct {
	Source string `json:"source"`
	Device string `json:"device"`
	Seq    int64  `json:"seq"`
	TimeMS int64  `json:"t_ms"`
}

type Snapshot struct {
	Run        string                `json:"run"`
	Status     string                `json:"status"`
	Signals    map[string]any        `json:"signals"`
	SignalMeta map[string]SignalMeta `json:"signal_meta"`
}

type Message struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

var (
	ErrBusy     = errors.New("replay already active")
	errDuration = errors.New("invalid speed or replay duration out of range")
)

// The same lock orders snapshot reads, state transitions and subscription.
// Network writes always run outside this lock.
type Player struct {
	mu        sync.Mutex
	current   Snapshot
	defaults  map[string]any
	active    chan struct{}
	listeners map[chan Message]struct{}
}

func New(dictionary ...store.Signal) *Player {
	p := &Player{defaults: map[string]any{}, listeners: make(map[chan Message]struct{})}
	for _, d := range dictionary {
		p.defaults[d.Signal] = nil
	}
	p.current = p.fresh("", "idle")
	return p
}

func (p *Player) fresh(run, status string) Snapshot {
	return Snapshot{Run: run, Status: status, Signals: maps.Clone(p.defaults), SignalMeta: map[string]SignalMeta{}}
}

func (p *Player) snapshotLocked() Snapshot {
	s := p.current
	s.Signals = maps.Clone(s.Signals)
	s.SignalMeta = maps.Clone(s.SignalMeta)
	return s
}

func (p *Player) State() Snapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.snapshotLocked()
}

func (p *Player) Subscribe() (<-chan Message, func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	ch := make(chan Message, 1024)
	ch <- Message{"snapshot", p.snapshotLocked()}
	p.listeners[ch] = struct{}{}
	return ch, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		delete(p.listeners, ch)
	}
}

func (p *Player) HasSignal(signal string) bool {
	_, ok := p.defaults[signal]
	return ok
}

func (p *Player) Publish(msg Message) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.publishLocked(msg)
}

func (p *Player) publishLocked(msg Message) {
	for ch := range p.listeners {
		select {
		case ch <- msg:
		default:
			// Disconnect a lagging viewer instead of hiding gaps or delaying playback.
			delete(p.listeners, ch)
			close(ch)
		}
	}
}

func (p *Player) Start(events []store.Event, speed float64) (Snapshot, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active != nil {
		return Snapshot{}, ErrBusy
	}
	if len(events) == 0 || !(speed > 0) || math.IsInf(speed, 0) ||
		float64(events[len(events)-1].TimeMS)*float64(time.Millisecond)/speed >= math.MaxInt64 {
		return Snapshot{}, errDuration
	}
	// A legacy recording remains queryable, but cannot expand the hardware snapshot.
	for _, e := range events {
		if _, ok := p.defaults[e.Signal]; len(p.defaults) != 0 && !ok {
			return Snapshot{}, fmt.Errorf("signal outside hardware dictionary: %s", e.Signal)
		}
	}
	p.active = make(chan struct{})
	p.current = p.fresh(events[0].Run, "playing")
	s := p.snapshotLocked()
	p.publishLocked(Message{"snapshot", s})
	go p.play(p.active, events, speed, time.Now())
	return s, nil
}

func (p *Player) Stop() Snapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active != nil {
		close(p.active)
		p.active = nil
		p.current.Status = "stopped"
		p.publishLocked(Message{"snapshot", p.snapshotLocked()})
	}
	return p.snapshotLocked()
}

func (p *Player) play(done <-chan struct{}, events []store.Event, speed float64, start time.Time) {
	for i, e := range events {
		// Absolute deadlines avoid accumulating scheduler delays.
		offset := time.Duration(float64(e.TimeMS) * float64(time.Millisecond) / speed)
		if wait := time.Until(start.Add(offset)); wait > 0 {
			select {
			case <-done:
				return
			case <-time.After(wait):
			}
		}
		p.mu.Lock()
		// A stop/restart can race with a timer becoming ready.
		if p.active != done {
			p.mu.Unlock()
			return
		}
		p.current.Signals[e.Signal] = e.Value
		p.current.SignalMeta[e.Signal] = SignalMeta{e.Source, e.Device, e.Seq, e.TimeMS}
		p.publishLocked(Message{"event", e})
		if i == len(events)-1 {
			p.active = nil
			p.current.Status = "completed"
			p.publishLocked(Message{"snapshot", p.snapshotLocked()})
		}
		p.mu.Unlock()
	}
}
