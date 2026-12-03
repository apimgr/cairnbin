package signal

import (
	"os"
	osSignal "os/signal"
)

// NotifyShutdown registers the platform's graceful-shutdown signals on ch.
func NotifyShutdown(ch chan<- os.Signal) {
	osSignal.Notify(ch, shutdownSignals()...)
}
