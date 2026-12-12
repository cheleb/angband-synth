// Package execproto is the WebSocket protocol of exec, angband.exec.v1 (api/exec.md): what angband-api and its
// clients share.
package execproto

import "github.com/cheleb/angband-synth/internal/api/gen"

// Protocol is the WebSocket subprotocol.
const Protocol = "angband.exec.v1"

// The channels: a binary frame's first byte.
const (
	Stdin      byte = 0
	Stdout     byte = 1
	Stderr     byte = 2
	Resize     byte = 3
	Exit       byte = 4
	CloseStdin byte = 5
)

// ExitFrame is the payload of an exit frame: the command's code, or why it couldn't run.
type ExitFrame struct {
	Code    *int         `json:"code,omitempty"`
	Problem *gen.Problem `json:"problem,omitempty"`
}

// Size is the payload of a resize frame.
type Size struct {
	Cols uint16 `json:"cols"`
	Rows uint16 `json:"rows"`
}
