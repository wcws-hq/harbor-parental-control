package platform

import "errors"

// maxOpenMessages caps how many on-screen messages can be open at once, so a
// flood of notifications cannot bury the child's screen.
const maxOpenMessages = 3

var errTooManyMessages = errors.New("too many messages are already on screen")

// messageSlots limits concurrent messages. Each running message holds one slot.
type messageSlots chan struct{}

func newMessageSlots() messageSlots { return make(messageSlots, maxOpenMessages) }

// start runs show in its own goroutine and returns immediately. It reports an
// error instead of starting when every slot is taken.
func (s messageSlots) start(show func()) error {
	select {
	case s <- struct{}{}:
	default:
		return errTooManyMessages
	}
	go func() {
		defer func() { <-s }()
		show()
	}()
	return nil
}
