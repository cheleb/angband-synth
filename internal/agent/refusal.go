package agent

import (
	"errors"
	"fmt"
)

// Refusal is an error the caller can act on, as opposed to the cluster failing: what they asked for is wrong (a
// profile, a credential, a name), or the cluster said no to it (a grant not accepted, an image off the contract). Its
// message is for people, unchanged; angband-api answers it by its kind instead of as an internal error.
type Refusal struct {
	Kind RefusalKind
	Msg  string
}

// RefusalKind says what kind of refusal.
type RefusalKind int

const (
	Invalid      RefusalKind = iota + 1 // what was asked for is wrong: a name, a profile, a credential
	Taken                               // the name belongs to another agent (another repository)
	Refused                             // the cluster refused it: a grant not accepted, an image, a clone
	Unavailable                         // a part of the cluster didn't answer (angband-authz)
	TooSlow                             // it didn't happen in time: an agent not ready
	NotInstalled                        // Angband isn't installed on the repository's owner (decision 8, step 14c)
)

func (r *Refusal) Error() string { return r.Msg }

func refuse(k RefusalKind, format string, a ...any) error {
	return &Refusal{Kind: k, Msg: fmt.Sprintf(format, a...)}
}

// RefusalOf is err's refusal, if it is one.
func RefusalOf(err error) (*Refusal, bool) {
	var r *Refusal
	ok := errors.As(err, &r)
	return r, ok
}
