package server

import (
	"errors"
	"math"
)

// inbound is every field a client may send. Unknown fields are ignored, so
// gesture sources can add their own data without breaking anything.
type inbound struct {
	Type string `json:"type"`

	// cursor
	X       *float64 `json:"x,omitempty"`
	Y       *float64 `json:"y,omitempty"`
	Visible *bool    `json:"visible,omitempty"`
	Pressed *bool    `json:"pressed,omitempty"`

	// gesture
	Name  string   `json:"name,omitempty"`
	Value *float64 `json:"value,omitempty"`

	// cmd
	Action   string   `json:"action,omitempty"`
	ID       string   `json:"id,omitempty"`
	Position *float64 `json:"position,omitempty"`
	Volume   *float64 `json:"volume,omitempty"`
	Delta    *float64 `json:"delta,omitempty"`

	// progress
	TrackID  string   `json:"trackId,omitempty"`
	Duration *float64 `json:"duration,omitempty"`
}

// relayed is the sanitised form of a cursor/gesture message that is forwarded
// to the other clients. Only known fields, clamped to safe ranges, get through.
type relayed struct {
	Type    string   `json:"type"`
	X       *float64 `json:"x,omitempty"`
	Y       *float64 `json:"y,omitempty"`
	Visible *bool    `json:"visible,omitempty"`
	Pressed *bool    `json:"pressed,omitempty"`
	Name    string   `json:"name,omitempty"`
	Value   *float64 `json:"value,omitempty"`
}

const maxNameLen = 40

var errBadMessage = errors.New("bad message")

// sanitize converts an inbound cursor or gesture message into its relayable form.
func (m *inbound) sanitize() (relayed, error) {
	switch m.Type {
	case "cursor":
		if m.X == nil || m.Y == nil || !finite(*m.X) || !finite(*m.Y) {
			return relayed{}, errBadMessage
		}
		x, y := clamp01(*m.X), clamp01(*m.Y)
		return relayed{Type: "cursor", X: &x, Y: &y, Visible: m.Visible, Pressed: m.Pressed}, nil
	case "gesture":
		if m.Name == "" || len(m.Name) > maxNameLen {
			return relayed{}, errBadMessage
		}
		out := relayed{Type: "gesture", Name: m.Name}
		if m.Value != nil && finite(*m.Value) {
			v := *m.Value
			out.Value = &v
		}
		// A gesture may carry the cursor position it happened at.
		if m.X != nil && m.Y != nil && finite(*m.X) && finite(*m.Y) {
			x, y := clamp01(*m.X), clamp01(*m.Y)
			out.X, out.Y = &x, &y
		}
		return out, nil
	}
	return relayed{}, errBadMessage
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func clamp01(v float64) float64 { return math.Max(0, math.Min(1, v)) }
