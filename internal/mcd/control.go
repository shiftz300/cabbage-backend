package mcd

import (
	"context"
	"errors"
	"maps"
)

var (
	ErrMotorUnavailable  = errors.New("MCD motor command not configured")
	ErrMotorDisconnected = errors.New("MCD motor control requires live feedback")
	ErrAdapterStopped    = errors.New("MCD adapter stopped")
)

func motorID(signal string) string {
	switch signal {
	case "motor.feed.enabled":
		return "feed"
	case "motor.blade.enabled":
		return "blade"
	case "motor.roller.enabled":
		return "roller"
	default:
		return ""
	}
}

func (l mcdLayout) stoppedMotors() map[string]bool {
	commands := make(map[string]bool)
	for _, field := range l.Fields {
		if id := motorID(field.Signal); id != "" {
			commands[id] = false
		}
	}
	return commands
}

type motorChange struct {
	id      string
	enabled bool
	reply   chan motorResult
}

type motorResult struct {
	state State
	err   error
}

// The receiver goroutine serializes manual commands with peer changes and timeouts.
func (a *Adapter) SetMotor(ctx context.Context, id string, enabled bool) (State, error) {
	if a == nil {
		return State{}, ErrMotorUnavailable
	}
	change := motorChange{id: id, enabled: enabled, reply: make(chan motorResult, 1)}
	select {
	case a.motorChanges <- change:
	case <-ctx.Done():
		return State{}, ctx.Err()
	case <-a.done:
		return State{}, ErrAdapterStopped
	}
	select {
	case result := <-change.reply:
		return result.state, result.err
	case <-a.done:
		return State{}, ErrAdapterStopped
	}
}

func (s *State) setMotor(id string, enabled bool) error {
	if _, exists := s.MotorCommands[id]; !exists {
		return ErrMotorUnavailable
	}
	if enabled && !s.Connected {
		return ErrMotorDisconnected
	}
	// State snapshots already delivered to HTTP or WebSocket readers remain immutable.
	s.MotorCommands = maps.Clone(s.MotorCommands)
	s.MotorCommands[id] = enabled
	return nil
}
