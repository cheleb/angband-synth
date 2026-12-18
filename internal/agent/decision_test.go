package agent

import "testing"

// angband-authz's lines about an agent that aren't a request's verdict aren't decisions: shown as one, each became a
// deny with no request (the API reports anything but an allow as a deny).
func TestDecisionFor(t *testing.T) {
	const at = `"time":"2026-12-18T08:52:00Z"`
	for line, want := range map[string]bool{
		`{` + at + `,"msg":"allow","namespace":"ns","agent":"a","host":"api.github.com","method":"GET","path":"/"}`:    true,
		`{` + at + `,"msg":"deny","namespace":"ns","agent":"a","host":"example.com","method":"GET","path":"/"}`:        true,
		`{` + at + `,"msg":"deny","agent":"a","host":"example.com","method":"GET","path":"/"}`:                         true, // before 7g: no namespace
		`{` + at + `,"msg":"allow","namespace":"other","agent":"a","host":"api.github.com","method":"GET","path":"/"}`: false,
		`{` + at + `,"msg":"allow","namespace":"ns","agent":"b","host":"api.github.com","method":"GET","path":"/"}`:    false,
		`{` + at + `,"msg":"pod mapped","ip":"10.0.0.1","pod":"agent-a-0","agent":"a"}`:                                false,
		`{` + at + `,"msg":"pod removed","ip":"10.0.0.1","pod":"agent-a-0","agent":"a","why":"not running"}`:           false,
		`not json`: false,
	} {
		if _, got := decisionFor(line, "ns", "a"); got != want {
			t.Errorf("%s: %v, want %v", line, got, want)
		}
	}
}
