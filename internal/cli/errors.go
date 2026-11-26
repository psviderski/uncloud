package cli

// CancelledError signals the user cancelled a command at a confirmation prompt or interrupted it, e.g. with Ctrl+C.
// Its message explains the outcome to the user, such as whether any changes were made.
type CancelledError struct {
	Message string
}

func (e *CancelledError) Error() string {
	return e.Message
}

// Cancelled returns a CancelledError carrying the given user-facing message.
func Cancelled(msg string) error {
	return &CancelledError{Message: msg}
}
