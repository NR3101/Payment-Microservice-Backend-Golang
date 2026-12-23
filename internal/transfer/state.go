package transfer

import "slices"

// State represents the state of a transfer in its saga lifecycle.
type State string

const (
	Pending      State = "pending"      // accepted: nothing has moved yet
	FundsHeld    State = "funds_held"   // the money left the sender and is in a hold
	Completed    State = "completed"    // the money has been moved to the receiver
	Compensating State = "compensating" // a later step failed: giving the hold back
	Failed       State = "failed"       // refused before anything moved
	Reversed     State = "reversed"     // the hold went back to the sender
)

// transitions defines the state machine: valid state transitions a transfer can make.
var transitions = map[State][]State{
	Pending:      {FundsHeld, Failed},
	FundsHeld:    {Completed, Compensating},
	Compensating: {Reversed},
}

// CanBecome checks if the transfer can transition from the current state to the next state.
func (s State) CanBecome(next State) bool {
	return slices.Contains(transitions[s], next)
}

// Final checks if the transfer is in a final state (no further transitions possible).
func (s State) Final() bool {
	return len(transitions[s]) == 0
}
